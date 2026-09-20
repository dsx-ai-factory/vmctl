// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// host-link presents the transparent link between a modeled DPU host port and
// the DPF-owned host-PF patch interface. It does not implement tenant network
// behavior; the real HBN and DPF service chain own that dataplane.
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"strings"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/subprocess"
)

const readyMarker = "/run/nico-local-host-link-ready"

type commandRunner func(string, ...string) error
type readyWriter func() error

type command struct {
	name string
	args []string
}

func main() {
	if err := run(runCommand, writeReadyMarker, func() error { return configurePF(commandOutput) }); err != nil {
		log.Printf("host-link: %v", err)
		os.Exit(1)
	}
}

func run(commandRun commandRunner, markReady readyWriter, preparePF func() error) error {
	// The modeled virtio host port feeds an OVS userspace system port without
	// userspace TSO. GRO can combine valid tenant TCP frames into oversized
	// packets before OVS sees them, losing bursts even when the wire MTUs fit.
	// Keep this virtual-hardware accommodation at ingress, before attaching
	// the PF endpoint; do not change tenant offloads, MTU, routing, or HBN policy.
	if err := commandRun("ethtool", "-K", "host0", "gro", "off"); err != nil {
		return &diagnostic.Error{
			Code:    diagnostic.CodeUnavailable,
			Summary: "Cannot disable modeled host-port receive coalescing",
			Fields:  []diagnostic.Field{{Label: "interface", Value: "host0"}},
			Cause:   err,
		}
	}
	if err := preparePF(); err != nil {
		return err
	}
	commands := []command{
		{name: "ovs-vsctl", args: []string{"--may-exist", "add-br", "br-vpc"}},
		{name: "ovs-vsctl", args: []string{"set", "Open_vSwitch", ".", "other_config:default-datapath-type=netdev"}},
		{name: "ovs-vsctl", args: []string{"set", "bridge", "br-vpc", "datapath_type=netdev"}},
		{name: "ovs-vsctl", args: []string{"--if-exists", "set", "bridge", "br-sfc", "datapath_type=netdev"}},
		{name: "ovs-vsctl", args: []string{"--if-exists", "set", "bridge", "br-hbn", "datapath_type=netdev"}},
		{name: "ovs-vsctl", args: []string{"set-fail-mode", "br-vpc", "standalone"}},
		{name: "ovs-vsctl", args: []string{"set", "bridge", "br-vpc", "stp_enable=false"}},
		// Retire the old raw-wire attachment and replace it atomically. The
		// endpoint carries the wire's MTU plus AF_PACKET VLAN frame headroom.
		{name: "ovs-vsctl", args: []string{"--if-exists", "del-port", "br-vpc", "host0", "--", "--may-exist", "add-port", "br-vpc", pfEndpoint}},
		{name: "ovs-ofctl", args: []string{"-O", "OpenFlow13", "del-flows", "br-vpc"}},
		{name: "ovs-ofctl", args: []string{"-O", "OpenFlow13", "add-flow", "br-vpc", "priority=0,actions=NORMAL"}},
		// OVS restores its saved flags when closing the old raw port. Assert
		// promiscuous receive AFTER that handoff so virtio still accepts VF MACs.
		{name: "ip", args: []string{"link", "set", "dev", "host0", "promisc", "on", "up"}},
		{name: "ip", args: []string{"link", "set", "dev", "br-vpc", "up"}},
	}
	for _, cmd := range commands {
		if err := commandRun(cmd.name, cmd.args...); err != nil {
			return fmt.Errorf("configure modeled DPU host link with %s: %w", cmd.name, err)
		}
	}
	if err := markReady(); err != nil {
		return fmt.Errorf("mark modeled DPU host link ready: %w", err)
	}
	return nil
}

func runCommand(name string, args ...string) error {
	_, err := commandOutput(name, args...)
	return err
}

func commandOutput(name string, args ...string) ([]byte, error) {
	output, err := subprocess.Output(context.Background(), subprocess.Spec{
		Operation: "configure modeled host link", Executable: name, Arguments: args, CaptureOutput: true,
	})
	if err != nil {
		fields := []diagnostic.Field{{Label: "command", Value: name + " " + strings.Join(args, " ")}}
		var process *subprocess.Failure
		if errors.As(err, &process) && strings.TrimSpace(process.Output) != "" {
			fields = append(fields, diagnostic.Field{Label: "tool output", Value: strings.TrimSpace(process.Output)})
		}
		return nil, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "Cannot configure modeled host link", Fields: fields, Cause: err}
	}
	return output, nil
}

func writeReadyMarker() error {
	return os.WriteFile(readyMarker, nil, 0o644) // #nosec G306 -- The empty readiness marker is public status; only root can write it.
}
