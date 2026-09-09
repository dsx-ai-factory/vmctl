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
	commands := []command{
		{name: "ovs-vsctl", args: []string{"--may-exist", "add-br", "br-vpc"}},
		{name: "ovs-vsctl", args: []string{"set-fail-mode", "br-vpc", "standalone"}},
		{name: "ovs-vsctl", args: []string{"set", "bridge", "br-vpc", "stp_enable=false"}},
		{name: "ovs-vsctl", args: []string{"--may-exist", "add-port", "br-vpc", "host0"}},
		{name: "ovs-vsctl", args: []string{"set", "interface", "host0", "mtu_request=1500"}},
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
