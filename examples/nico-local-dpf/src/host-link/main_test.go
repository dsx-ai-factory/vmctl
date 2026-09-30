// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"reflect"
	"testing"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
)

func TestRunBuildsOnlyTransparentHostLink(t *testing.T) {
	var got []command
	runner := func(name string, args ...string) error {
		got = append(got, command{name: name, args: append([]string(nil), args...)})
		return nil
	}
	marked := false
	if err := run(runner, func() error { marked = true; return nil }, func() error { return nil }); err != nil {
		t.Fatalf("run() error = %v", err)
	}
	want := []command{
		{name: "ethtool", args: []string{"-K", "host0", "gro", "off"}},
		{name: "ovs-vsctl", args: []string{"--may-exist", "add-br", "br-vpc"}},
		{name: "ovs-vsctl", args: []string{"set", "Open_vSwitch", ".", "other_config:default-datapath-type=system"}},
		{name: "ovs-vsctl", args: []string{"set", "bridge", "br-vpc", "datapath_type=system"}},
		{name: "ovs-vsctl", args: []string{"--if-exists", "set", "bridge", "br-sfc", "datapath_type=system"}},
		{name: "ovs-vsctl", args: []string{"--if-exists", "set", "bridge", "br-hbn", "datapath_type=system"}},
		{name: "ovs-vsctl", args: []string{"set-fail-mode", "br-vpc", "standalone"}},
		{name: "ovs-vsctl", args: []string{"set", "bridge", "br-vpc", "stp_enable=false"}},
		{name: "ovs-vsctl", args: []string{"--if-exists", "del-port", "br-vpc", "host0", "--", "--may-exist", "add-port", "br-vpc", "hostpf0"}},
		{name: "ovs-ofctl", args: []string{"-O", "OpenFlow13", "del-flows", "br-vpc"}},
		{name: "ovs-ofctl", args: []string{"-O", "OpenFlow13", "add-flow", "br-vpc", "priority=0,actions=NORMAL"}},
		{name: "ip", args: []string{"link", "set", "dev", "host0", "promisc", "on", "up"}},
		{name: "ip", args: []string{"link", "set", "dev", "br-vpc", "up"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("commands = %#v, want %#v", got, want)
	}
	if !marked {
		t.Fatal("host link was not marked ready")
	}
}

func TestRunReturnsCommandFailureWithoutMarkingReady(t *testing.T) {
	want := errors.New("OVS unavailable")
	marked := false
	err := run(func(name string, _ ...string) error {
		if name == "ethtool" {
			return nil
		}
		return want
	}, func() error {
		marked = true
		return nil
	}, func() error { return nil })
	if !errors.Is(err, want) {
		t.Fatalf("run() error = %v, want wrapped %v", err, want)
	}
	if marked {
		t.Fatal("failed host link was marked ready")
	}
}

func TestRunGROFailureStopsBeforeOVSAndReadiness(t *testing.T) {
	want := errors.New("operation not supported")
	var got []command
	marked := false
	err := run(func(name string, args ...string) error {
		got = append(got, command{name: name, args: append([]string(nil), args...)})
		if name == "ethtool" {
			return want
		}
		return nil
	}, func() error { marked = true; return nil }, func() error { t.Fatal("PF configured after offload failure"); return nil })
	if !errors.Is(err, want) || !diagnostic.IsCode(err, diagnostic.CodeUnavailable) {
		t.Fatalf("run() error = %v, want classified and wrapped %v", err, want)
	}
	const message = "Cannot disable modeled host-port receive coalescing\n  interface: host0\n  system error: operation not supported"
	if err.Error() != message {
		t.Fatalf("run() error = %q, want %q", err.Error(), message)
	}
	commands := []command{{name: "ethtool", args: []string{"-K", "host0", "gro", "off"}}}
	if !reflect.DeepEqual(got, commands) || marked {
		t.Fatalf("failed offload setup proceeded: commands=%#v, ready=%v", got, marked)
	}
}

func TestRunReturnsReadyMarkerFailure(t *testing.T) {
	want := errors.New("read-only runtime directory")
	err := run(func(string, ...string) error { return nil }, func() error { return want }, func() error { return nil })
	if !errors.Is(err, want) {
		t.Fatalf("run() error = %v, want wrapped %v", err, want)
	}
}
