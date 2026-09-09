// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"reflect"
	"testing"
)

func TestRunBuildsOnlyTransparentHostLink(t *testing.T) {
	var got []command
	runner := func(name string, args ...string) error {
		got = append(got, command{name: name, args: append([]string(nil), args...)})
		return nil
	}
	marked := false
	if err := run(runner, func() error { marked = true; return nil }); err != nil {
		t.Fatalf("run() error = %v", err)
	}
	want := []command{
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
	err := run(func(string, ...string) error { return want }, func() error {
		marked = true
		return nil
	})
	if !errors.Is(err, want) {
		t.Fatalf("run() error = %v, want wrapped %v", err, want)
	}
	if marked {
		t.Fatal("failed host link was marked ready")
	}
}

func TestRunReturnsReadyMarkerFailure(t *testing.T) {
	want := errors.New("read-only runtime directory")
	err := run(func(string, ...string) error { return nil }, func() error { return want })
	if !errors.Is(err, want) {
		t.Fatalf("run() error = %v, want wrapped %v", err, want)
	}
}
