// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/nvidia-dev/vmctl/internal/clients/dpuovs"
	"github.com/nvidia-dev/vmctl/library/dpu/shims/nvue"
)

const (
	behavioralBridge = "br-vpc"
	hostPort         = "host0"
	dpfPatchPort     = "pf0hpf_if"
	fabricPort       = "p0"
	tunnelPortPrefix = "nico-vxlan0"
)

type dpfRunner struct {
	delegate   nvue.Runner
	linkExists func(string) (bool, error)
}

func (r dpfRunner) Run(ctx context.Context, executable string, arguments ...string) (string, error) {
	if tunnel, ok, err := parseTunnelAdd(executable, arguments); err != nil {
		return "", err
	} else if ok {
		return "", r.addKernelTunnel(ctx, tunnel)
	}
	if executable == "ovs-vsctl" && slices.Equal(arguments, []string{
		"--may-exist", "add-port", behavioralBridge, dpfPatchPort,
		"--", "set", "interface", dpfPatchPort, "type=internal",
	}) {
		// DPF owns this port as the peer of its native br-sfc patch interface.
		return "", nil
	}
	if executable == "ip" && slices.Equal(arguments, []string{
		"link", "set", "dev", dpfPatchPort, "up",
	}) {
		// OVS patch ports do not have a Linux netdev to bring up.
		return "", nil
	}
	if executable == "ovs-ofctl" && len(arguments) == 3 &&
		arguments[0] == "add-flow" && arguments[1] == behavioralBridge {
		switch {
		case strings.HasPrefix(arguments[2], "priority=100,in_port="+hostPort+",actions=output:nico-vxlan0"):
			for _, flow := range []string{
				"priority=190,in_port=" + hostPort + ",arp,actions=output:" + dpfPatchPort,
				"priority=190,in_port=" + hostPort + ",ip,nw_dst=169.254.169.252/30,actions=output:" + dpfPatchPort,
			} {
				if _, err := r.delegate.Run(ctx, executable, "add-flow", behavioralBridge, flow); err != nil {
					return "", fmt.Errorf("add DPF host-service flow: %w", err)
				}
			}
			return r.delegate.Run(ctx, executable, "add-flow", behavioralBridge,
				"priority=100,in_port="+hostPort+",actions=output:"+tunnelPortPrefix)
		case strings.HasPrefix(arguments[2], "priority=100,in_port="+tunnelPortPrefix+"-"):
			// The kernel represents all remote VTEPs through one multipoint VXLAN
			// netdevice, so per-peer synthetic OVS input ports do not exist.
			return "", nil
		case arguments[2] == "priority=200,in_port="+dpfPatchPort+",udp,tp_src=67,tp_dst=68,actions=output:"+hostPort:
			if _, err := r.delegate.Run(ctx, executable, "add-flow", behavioralBridge,
				"priority=190,in_port="+dpfPatchPort+",actions=output:"+hostPort); err != nil {
				return "", fmt.Errorf("add DPF service-return flow: %w", err)
			}
		}
	}
	return r.delegate.Run(ctx, executable, arguments...)
}

type tunnelAdd struct {
	name     string
	localIP  string
	remoteIP string
	vni      string
	vlan     string
}

func parseTunnelAdd(executable string, arguments []string) (tunnelAdd, bool, error) {
	if executable != "ovs-vsctl" || len(arguments) < 10 ||
		!slices.Equal(arguments[:3], []string{"--may-exist", "add-port", behavioralBridge}) ||
		!strings.HasPrefix(arguments[3], tunnelPortPrefix) {
		return tunnelAdd{}, false, nil
	}
	name := arguments[3]
	if name != tunnelPortPrefix {
		index := strings.TrimPrefix(name, tunnelPortPrefix+"-")
		if index == name || index == "" {
			return tunnelAdd{}, false, fmt.Errorf("invalid behavioral tunnel name %q", name)
		}
		if _, err := strconv.Atoi(index); err != nil {
			return tunnelAdd{}, false, fmt.Errorf("invalid behavioral tunnel name %q", name)
		}
	}
	if !slices.Equal(arguments[4:8], []string{"--", "set", "interface", name}) {
		return tunnelAdd{}, false, fmt.Errorf("invalid behavioral tunnel command for %s", name)
	}
	options := make(map[string]string, len(arguments)-8)
	for _, argument := range arguments[8:] {
		key, value, found := strings.Cut(argument, "=")
		if !found {
			return tunnelAdd{}, false, fmt.Errorf("invalid behavioral tunnel option %q", argument)
		}
		options[key] = value
	}
	if options["type"] != "vxlan" {
		return tunnelAdd{}, false, fmt.Errorf("behavioral tunnel %s must be VXLAN", name)
	}
	for _, key := range []string{"options:local_ip", "options:remote_ip"} {
		address, err := netip.ParseAddr(options[key])
		if err != nil || !address.Is4() {
			return tunnelAdd{}, false, fmt.Errorf("behavioral tunnel %s has invalid %s", name, key)
		}
	}
	vni, err := strconv.Atoi(options["options:key"])
	if err != nil || vni < 1 || vni > 16777215 {
		return tunnelAdd{}, false, fmt.Errorf("behavioral tunnel %s has invalid VNI", name)
	}
	vlan := options["external_ids:nico-vlan"]
	if _, err := strconv.Atoi(vlan); err != nil {
		return tunnelAdd{}, false, fmt.Errorf("behavioral tunnel %s has invalid VLAN metadata", name)
	}
	return tunnelAdd{
		name:     name,
		localIP:  options["options:local_ip"],
		remoteIP: options["options:remote_ip"],
		vni:      strconv.Itoa(vni),
		vlan:     vlan,
	}, true, nil
}

func (r dpfRunner) addKernelTunnel(ctx context.Context, tunnel tunnelAdd) error {
	exists := r.linkExists
	if exists == nil {
		exists = systemLinkExists
	}
	present, err := exists(tunnelPortPrefix)
	if err != nil {
		return err
	}
	if tunnel.name != tunnelPortPrefix {
		if !present {
			return fmt.Errorf("add peer %s before kernel tunnel %s exists", tunnel.remoteIP, tunnelPortPrefix)
		}
		if _, err := r.delegate.Run(ctx, "bridge", "fdb", "append", "00:00:00:00:00:00",
			"dev", tunnelPortPrefix, "dst", tunnel.remoteIP); err != nil {
			return fmt.Errorf("add VXLAN flood peer %s: %w", tunnel.remoteIP, err)
		}
		return nil
	}
	if present {
		if _, err := r.delegate.Run(ctx, "ip", "link", "delete", "dev", tunnelPortPrefix); err != nil {
			return fmt.Errorf("remove stale kernel tunnel %s: %w", tunnelPortPrefix, err)
		}
	}
	if _, err := r.delegate.Run(ctx, "ip", "link", "add", tunnelPortPrefix,
		"type", "vxlan", "id", tunnel.vni, "local", tunnel.localIP,
		"dstport", "4789", "dev", fabricPort); err != nil {
		return fmt.Errorf("create kernel tunnel %s: %w", tunnelPortPrefix, err)
	}
	cleanup := func() error {
		_, detachErr := r.delegate.Run(ctx, "ovs-vsctl", "--if-exists", "del-port", behavioralBridge, tunnelPortPrefix)
		if detachErr != nil {
			detachErr = fmt.Errorf("detach incomplete kernel tunnel %s: %w", tunnelPortPrefix, detachErr)
		}
		_, cleanupErr := r.delegate.Run(ctx, "ip", "link", "delete", "dev", tunnelPortPrefix)
		if cleanupErr != nil {
			cleanupErr = fmt.Errorf("remove incomplete kernel tunnel %s: %w", tunnelPortPrefix, cleanupErr)
		}
		return errors.Join(detachErr, cleanupErr)
	}
	if _, err := r.delegate.Run(ctx, "ip", "link", "set", "dev", tunnelPortPrefix, "up"); err != nil {
		return errors.Join(fmt.Errorf("bring up kernel tunnel %s: %w", tunnelPortPrefix, err), cleanup())
	}
	_, err = r.delegate.Run(ctx, "ovs-vsctl", "--may-exist", "add-port", behavioralBridge, tunnelPortPrefix,
		"--", "set", "interface", tunnelPortPrefix, "type=system", "external_ids:nico-vlan="+tunnel.vlan)
	if err != nil {
		return errors.Join(fmt.Errorf("attach kernel tunnel %s to %s: %w", tunnelPortPrefix, behavioralBridge, err), cleanup())
	}
	if _, err := r.delegate.Run(ctx, "bridge", "fdb", "append", "00:00:00:00:00:00",
		"dev", tunnelPortPrefix, "dst", tunnel.remoteIP); err != nil {
		return errors.Join(fmt.Errorf("add VXLAN flood peer %s: %w", tunnel.remoteIP, err), cleanup())
	}
	return nil
}

func systemLinkExists(name string) (bool, error) {
	_, err := os.Stat(filepath.Join("/sys/class/net", name))
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, os.ErrNotExist):
		return false, nil
	default:
		return false, fmt.Errorf("inspect kernel link %s: %w", name, err)
	}
}

type routedDPFDataplane struct {
	delegate    nvue.Dataplane
	runner      nvue.Runner
	gatewayMAC  string
	hostPeerMAC string
}

func (d routedDPFDataplane) Apply(ctx context.Context, projection *nvue.Projection) error {
	if err := d.delegate.Apply(ctx, projection); err != nil {
		return err
	}
	if projection == nil || projection.HostGateway == "" || projection.HostAddress == "" {
		return nil
	}
	ports, err := d.runner.Run(ctx, "ovs-vsctl", "list-ports", behavioralBridge)
	if err != nil {
		return fmt.Errorf("list behavioral bridge ports: %w", err)
	}
	flows := []string{
		"priority=210,in_port=" + hostPort + ",arp,arp_op=1,arp_tpa=" + projection.HostGateway +
			",actions=move:NXM_OF_ETH_SRC[]->NXM_OF_ETH_DST[],set_field:" + d.gatewayMAC +
			"->eth_src,load:0x2->NXM_OF_ARP_OP[],move:NXM_NX_ARP_SHA[]->NXM_NX_ARP_THA[]," +
			"move:NXM_OF_ARP_SPA[]->NXM_OF_ARP_TPA[],set_field:" + d.gatewayMAC +
			"->arp_sha,set_field:" + projection.HostGateway + "->arp_spa,IN_PORT",
		"priority=195,in_port=" + hostPort + ",ip,nw_dst=" + projection.HostGateway + ",actions=output:" + dpfPatchPort,
	}
	for _, port := range strings.Fields(ports) {
		if !strings.HasPrefix(port, tunnelPortPrefix) {
			continue
		}
		flows = append(flows, "priority=195,in_port="+port+",ip,nw_dst="+projection.HostAddress+
			",actions=dec_ttl,mod_dl_dst:"+d.hostPeerMAC+",output:"+hostPort)
	}
	for _, flow := range flows {
		if _, err := d.runner.Run(ctx, "ovs-ofctl", "add-flow", behavioralBridge, flow); err != nil {
			return fmt.Errorf("add routed DPF host flow: %w", err)
		}
	}
	return nil
}

func hardwareMAC(lookup func(string) string, name string) (string, error) {
	value := lookup(name)
	address, err := net.ParseMAC(value)
	if err != nil || len(address) != 6 || address[0]&1 != 0 {
		return "", fmt.Errorf("%s must be a unicast MAC address", name)
	}
	return address.String(), nil
}

func main() {
	config, err := nvue.ConfigFromEnvironment(os.Getenv)
	if err != nil {
		log.Printf("nico-hardware-shim: %v", err)
		os.Exit(1)
	}
	logger := log.New(os.Stderr, "nico-hardware-shim: ", log.LstdFlags|log.LUTC)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	gatewayMAC, err := hardwareMAC(os.Getenv, "DPU_HOST_MAC")
	if err != nil {
		logger.Print(err)
		os.Exit(1)
	}
	peerMAC, err := hardwareMAC(os.Getenv, "DPU_HOST_PEER_MAC")
	if err != nil {
		logger.Print(err)
		os.Exit(1)
	}
	runner := dpfRunner{delegate: dpuovs.NewLive()}
	service := nvue.NewService(config, logger, runner)
	service.Dataplane = routedDPFDataplane{
		delegate:    nvue.OVSDataplane{Config: config, Runner: runner},
		runner:      runner,
		gatewayMAC:  gatewayMAC,
		hostPeerMAC: peerMAC,
	}
	if err := service.Run(ctx); err != nil {
		logger.Print(err)
		os.Exit(1)
	}
}
