// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// host-link presents the transparent link between a modeled DPU host port and
// the DPF-owned host-PF patch interface. It does not implement tenant network
// behavior; the real HBN and DPF service chain own that dataplane.
package main

import (
	"fmt"
	"log"
	"os"
	"os/exec"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
)

const readyMarker = "/run/nico-local-host-link-ready"

type commandRunner func(string, ...string) error
type readyWriter func() error

type command struct {
	name string
	args []string
}

func main() {
	if err := run(runCommand, writeReadyMarker); err != nil {
		log.Printf("host-link: %v", err)
		os.Exit(1)
	}
}

func run(commandRun commandRunner, markReady readyWriter) error {
	// The modeled virtio host port feeds an OVS userspace system port without
	// userspace TSO. GRO can combine valid tenant TCP frames into oversized
	// packets before OVS sees them, losing bursts even when the wire MTUs fit.
	// Keep this virtual-hardware accommodation at ingress, before attaching
	// host0; do not change tenant offloads, MTU, routing, or native HBN policy.
	if err := commandRun("ethtool", "-K", "host0", "gro", "off"); err != nil {
		return &diagnostic.Error{
			Code:    diagnostic.CodeUnavailable,
			Summary: "Cannot disable modeled host-port receive coalescing",
			Fields:  []diagnostic.Field{{Label: "interface", Value: "host0"}},
			Cause:   err,
		}
	}
	commands := []command{
		{name: "ovs-vsctl", args: []string{"--may-exist", "add-br", "br-vpc"}},
		{name: "ovs-vsctl", args: []string{"set", "Open_vSwitch", ".", "other_config:default-datapath-type=netdev"}},
		{name: "ovs-vsctl", args: []string{"set", "bridge", "br-vpc", "datapath_type=netdev"}},
		{name: "ovs-vsctl", args: []string{"--if-exists", "set", "bridge", "br-sfc", "datapath_type=netdev"}},
		{name: "ovs-vsctl", args: []string{"--if-exists", "set", "bridge", "br-hbn", "datapath_type=netdev"}},
		{name: "ovs-vsctl", args: []string{"set-fail-mode", "br-vpc", "standalone"}},
		{name: "ovs-vsctl", args: []string{"set", "bridge", "br-vpc", "stp_enable=false"}},
		{name: "ovs-vsctl", args: []string{"--may-exist", "add-port", "br-vpc", "host0"}},
		// Match the example's jumbo-capable host wire. NICo owns the tenant
		// DHCP MTU (9000); this transparent port must not truncate its frames.
		{name: "ovs-vsctl", args: []string{"set", "interface", "host0", "mtu_request=9000"}},
		{name: "ovs-ofctl", args: []string{"-O", "OpenFlow13", "del-flows", "br-vpc"}},
		{name: "ovs-ofctl", args: []string{"-O", "OpenFlow13", "add-flow", "br-vpc", "priority=0,actions=NORMAL"}},
		{name: "ip", args: []string{"link", "set", "dev", "host0", "up"}},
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
	cmd := exec.Command(name, args...)
	if output, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%s: %w: %s", name, err, output)
	}
	return nil
}

func writeReadyMarker() error {
	return os.WriteFile(readyMarker, nil, 0o644)
}
