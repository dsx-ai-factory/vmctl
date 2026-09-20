// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nvue

import (
	"context"
	"encoding/json"
	"fmt"
	"net/netip"
	"strconv"
	"strings"
)

// Projection is the concrete OVS state derived from one NICo/NVUE revision.
type Projection struct {
	VLAN        int    `json:"vlan,omitempty"`
	VNI         int    `json:"vni"`
	HostGateway string `json:"host_gateway,omitempty"`
	HostAddress string `json:"host_address,omitempty"`
}

// Runner invokes the fixed host tools behind the repository's client boundary.
type Runner interface {
	Run(context.Context, string, ...string) (string, error)
}

// Dataplane is the extension boundary for development implementations of HBN.
type Dataplane interface {
	Apply(context.Context, *Projection) error
}

// OVSDataplane projects accepted NVUE intent into Open vSwitch.
type OVSDataplane struct {
	Config Config
	Runner Runner
}

// Apply reconciles the requested projection and withdraws it when projection is nil.
func (d OVSDataplane) Apply(ctx context.Context, projection *Projection) error {
	if projection == nil {
		return d.run(ctx, "ovs-vsctl", "--if-exists", "del-br", bridgeName)
	}
	localIP := d.Config.FabricIP.String()
	remoteIPs := make([]string, 0, len(d.Config.FabricPeerIPs))
	for _, peer := range d.Config.FabricPeerIPs {
		remoteIPs = append(remoteIPs, peer.String())
	}
	commands := [][]string{
		{"ovs-vsctl", "--may-exist", "add-br", bridgeName},
		{"ovs-vsctl", "set", "bridge", bridgeName, "fail_mode=secure", "stp_enable=false"},
		{"ovs-vsctl", "--may-exist", "add-port", bridgeName, hostPort},
		{"ovs-vsctl", "--may-exist", "add-port", bridgeName, dhcpPort, "--", "set", "interface", dhcpPort, "type=internal"},
	}
	for _, command := range commands {
		if err := d.run(ctx, command...); err != nil {
			return err
		}
	}
	ports, err := d.Runner.Run(ctx, "ovs-vsctl", "list-ports", bridgeName)
	if err != nil {
		return err
	}
	for _, port := range strings.Fields(ports) {
		if strings.HasPrefix(port, tunnelPortPrefix) {
			if err := d.run(ctx, "ovs-vsctl", "--if-exists", "del-port", bridgeName, port); err != nil {
				return err
			}
		}
	}
	tunnelPorts := make([]string, 0, len(remoteIPs))
	for index, peer := range remoteIPs {
		tunnelPort := tunnelPortPrefix
		if index > 0 {
			tunnelPort += "-" + strconv.Itoa(index)
		}
		tunnelPorts = append(tunnelPorts, tunnelPort)
		arguments := []string{"--may-exist", "add-port", bridgeName, tunnelPort, "--", "set", "interface", tunnelPort, "type=vxlan",
			"options:local_ip=" + localIP, "options:remote_ip=" + peer,
			"options:key=" + strconv.Itoa(projection.VNI),
			"external_ids:nico-vlan=" + strconv.Itoa(projection.VLAN)}
		if err := d.run(ctx, append([]string{"ovs-vsctl"}, arguments...)...); err != nil {
			return err
		}
	}
	for _, command := range [][]string{
		{"ip", "link", "set", "dev", hostPort, "up"},
		{"ip", "link", "set", "dev", dhcpPort, "up"},
		{"ip", "link", "set", "dev", bridgeName, "up"},
		{"ovs-ofctl", "del-flows", bridgeName},
	} {
		if err := d.run(ctx, command...); err != nil {
			return err
		}
	}
	hostActions := make([]string, 0, len(tunnelPorts))
	for _, tunnelPort := range tunnelPorts {
		hostActions = append(hostActions, "output:"+tunnelPort)
	}
	flows := []string{
		"priority=200,in_port=" + hostPort + ",udp,tp_src=68,tp_dst=67,actions=output:" + dhcpPort,
		"priority=200,in_port=" + dhcpPort + ",udp,tp_src=67,tp_dst=68,actions=output:" + hostPort,
		"priority=100,in_port=" + hostPort + ",actions=" + strings.Join(hostActions, ","),
	}
	for _, tunnelPort := range tunnelPorts {
		flows = append(flows, "priority=100,in_port="+tunnelPort+",actions=output:"+hostPort)
	}
	flows = append(flows, "priority=0,actions=drop")
	for _, flow := range flows {
		if err := d.run(ctx, "ovs-ofctl", "add-flow", bridgeName, flow); err != nil {
			return err
		}
	}
	return nil
}

func (d OVSDataplane) run(ctx context.Context, command ...string) error {
	_, err := d.Runner.Run(ctx, command[0], command[1:]...)
	return err
}

// ExtractDataplane translates the NVUE subset emitted by the real DPU agent.
func ExtractDataplane(config map[string]any) (*Projection, error) {
	interfaces := objectValue(config["interface"])
	var accessVLAN *int
	for _, name := range []string{"pf0hpf_if", "pf0vf0_if"} {
		access := nestedValue(objectValue(interfaces[name]), "bridge", "domain", "br_default", "access")
		if access == nil {
			continue
		}
		value, err := integerValue(access)
		if err != nil {
			return nil, fmt.Errorf("host access VLAN is invalid: %w", err)
		}
		accessVLAN = &value
		break
	}
	if accessVLAN == nil {
		return extractRoutedDataplane(config, interfaces)
	}
	bridge := nestedObject(config, "bridge", "domain", "br_default")
	vlans := objectValue(bridge["vlan"])
	vnis := objectValue(objectValue(vlans[strconv.Itoa(*accessVLAN)])["vni"])
	if len(vnis) != 1 {
		return nil, fmt.Errorf("host access VLAN must map to exactly one VNI")
	}
	for vniText := range vnis {
		vni, err := strconv.Atoi(vniText)
		if err != nil {
			return nil, fmt.Errorf("NVUE VNI %q is not numeric", vniText)
		}
		return &Projection{VLAN: *accessVLAN, VNI: vni}, nil
	}
	return nil, nil
}

func extractRoutedDataplane(config map[string]any, interfaces map[string]any) (*Projection, error) {
	var hostInterface map[string]any
	for _, name := range []string{"pf0hpf_if", "pf0vf0_if"} {
		hostInterface = objectValue(interfaces[name])
		if hostInterface != nil {
			break
		}
	}
	vrfName, _ := nestedValue(hostInterface, "ip", "vrf").(string)
	if !strings.HasPrefix(vrfName, "vpc_") {
		return nil, nil
	}
	vnis := objectValue(nestedValue(objectValue(config["vrf"]), vrfName, "evpn", "vni"))
	if len(vnis) != 1 {
		return nil, fmt.Errorf("host routed VRF must map to exactly one EVPN VNI")
	}
	for vniText := range vnis {
		vni, err := strconv.Atoi(vniText)
		if err != nil {
			return nil, fmt.Errorf("NVUE VNI %q is not numeric", vniText)
		}
		gateway, host, err := routedHostPair(hostInterface)
		if err != nil {
			return nil, err
		}
		return &Projection{
			VNI:         vni,
			HostGateway: gateway.String(),
			HostAddress: host.String(),
		}, nil
	}
	return nil, nil
}

func routedHostPair(hostInterface map[string]any) (netip.Addr, netip.Addr, error) {
	addresses := objectValue(nestedValue(hostInterface, "ip", "address"))
	var gateway netip.Addr
	for text := range addresses {
		prefix, err := netip.ParsePrefix(text)
		if err != nil || !prefix.Addr().Is4() || prefix.Bits() != 31 {
			continue
		}
		if gateway.IsValid() {
			return netip.Addr{}, netip.Addr{}, fmt.Errorf("host routed interface must have exactly one IPv4 /31 address")
		}
		gateway = prefix.Addr()
	}
	if !gateway.IsValid() {
		return netip.Addr{}, netip.Addr{}, fmt.Errorf("host routed interface must have exactly one IPv4 /31 address")
	}
	prefix, err := netip.ParsePrefix(gateway.String() + "/31")
	if err != nil {
		return netip.Addr{}, netip.Addr{}, fmt.Errorf("derive host routed prefix: %w", err)
	}
	host := prefix.Masked().Addr()
	if host == gateway {
		host = host.Next()
	}
	return gateway, host, nil
}

func nestedObject(root map[string]any, path ...string) map[string]any {
	return objectValue(nestedValue(root, path...))
}

func nestedValue(root map[string]any, path ...string) any {
	var current any = root
	for _, element := range path {
		object := objectValue(current)
		if object == nil {
			return nil
		}
		current = object[element]
	}
	return current
}

func objectValue(value any) map[string]any {
	object, _ := value.(map[string]any)
	return object
}

func integerValue(value any) (int, error) {
	switch typed := value.(type) {
	case json.Number:
		result, err := strconv.Atoi(typed.String())
		if err != nil {
			return 0, err
		}
		return result, nil
	case float64:
		result := int(typed)
		if float64(result) != typed {
			return 0, fmt.Errorf("%v is not an integer", typed)
		}
		return result, nil
	case string:
		return strconv.Atoi(typed)
	default:
		return 0, fmt.Errorf("%v is not numeric", value)
	}
}
