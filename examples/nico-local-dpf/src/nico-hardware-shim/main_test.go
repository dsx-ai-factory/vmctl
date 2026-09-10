// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/nvidia-dev/vmctl/library/dpu/shims/nvue"
)

type recordedCommand struct {
	executable string
	arguments  []string
}

type recordingRunner struct {
	commands []recordedCommand
	err      error
	result   func(recordedCommand) (string, error)
}

func (r *recordingRunner) Run(_ context.Context, executable string, arguments ...string) (string, error) {
	command := recordedCommand{executable: executable, arguments: arguments}
	r.commands = append(r.commands, command)
	if r.result != nil {
		return r.result(command)
	}
	return "", r.err
}

type recordingDataplane struct {
	projection *nvue.Projection
	err        error
}

func (d *recordingDataplane) Apply(_ context.Context, projection *nvue.Projection) error {
	d.projection = projection
	return d.err
}

func TestDPFRunnerLeavesServicePatchOwnedByDPF(t *testing.T) {
	delegate := &recordingRunner{}
	runner := dpfRunner{delegate: delegate}

	if _, err := runner.Run(t.Context(), "ovs-vsctl",
		"--may-exist", "add-port", behavioralBridge, dpfPatchPort,
		"--", "set", "interface", dpfPatchPort, "type=internal"); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if len(delegate.commands) != 0 {
		t.Fatalf("delegate commands = %#v, want none", delegate.commands)
	}
}

func TestDPFRunnerDoesNotBringUpPatchAsLinuxNetdev(t *testing.T) {
	delegate := &recordingRunner{}
	runner := dpfRunner{delegate: delegate}

	if _, err := runner.Run(t.Context(), "ip", "link", "set", "dev", dpfPatchPort, "up"); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if len(delegate.commands) != 0 {
		t.Fatalf("delegate commands = %#v, want none", delegate.commands)
	}
}

func TestDPFRunnerRoutesHostServicesThroughDPFPatch(t *testing.T) {
	delegate := &recordingRunner{}
	runner := dpfRunner{delegate: delegate}
	flow := "priority=100,in_port=" + hostPort + ",actions=output:nico-vxlan0"

	if _, err := runner.Run(t.Context(), "ovs-ofctl", "add-flow", behavioralBridge, flow); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	want := []recordedCommand{
		{executable: "ovs-ofctl", arguments: []string{"add-flow", behavioralBridge,
			"priority=190,in_port=" + hostPort + ",arp,actions=output:" + dpfPatchPort}},
		{executable: "ovs-ofctl", arguments: []string{"add-flow", behavioralBridge,
			"priority=190,in_port=" + hostPort + ",ip,nw_dst=169.254.169.252/30,actions=output:" + dpfPatchPort}},
		{executable: "ovs-ofctl", arguments: []string{"add-flow", behavioralBridge, flow}},
	}
	if !reflect.DeepEqual(delegate.commands, want) {
		t.Fatalf("delegate commands = %#v, want %#v", delegate.commands, want)
	}
}

func TestDPFRunnerRoutesServiceReturnsToHost(t *testing.T) {
	delegate := &recordingRunner{}
	runner := dpfRunner{delegate: delegate}
	flow := "priority=200,in_port=" + dpfPatchPort + ",udp,tp_src=67,tp_dst=68,actions=output:" + hostPort

	if _, err := runner.Run(t.Context(), "ovs-ofctl", "add-flow", behavioralBridge, flow); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	want := []recordedCommand{
		{executable: "ovs-ofctl", arguments: []string{"add-flow", behavioralBridge,
			"priority=190,in_port=" + dpfPatchPort + ",actions=output:" + hostPort}},
		{executable: "ovs-ofctl", arguments: []string{"add-flow", behavioralBridge, flow}},
	}
	if !reflect.DeepEqual(delegate.commands, want) {
		t.Fatalf("delegate commands = %#v, want %#v", delegate.commands, want)
	}
}

func TestDPFRunnerReturnsSupplementalFlowFailure(t *testing.T) {
	want := errors.New("OVS unavailable")
	delegate := &recordingRunner{err: want}
	runner := dpfRunner{delegate: delegate}
	flow := "priority=100,in_port=" + hostPort + ",actions=output:nico-vxlan0"

	_, err := runner.Run(t.Context(), "ovs-ofctl", "add-flow", behavioralBridge, flow)
	if !errors.Is(err, want) {
		t.Fatalf("Run() error = %v, want wrapped %v", err, want)
	}
}

func TestDPFRunnerCreatesKernelVXLANPort(t *testing.T) {
	delegate := &recordingRunner{}
	runner := dpfRunner{
		delegate: delegate,
		linkExists: func(name string) (bool, error) {
			if name != "nico-vxlan0" {
				t.Fatalf("linkExists(%q)", name)
			}
			return false, nil
		},
	}

	if _, err := runner.Run(t.Context(), "ovs-vsctl",
		"--may-exist", "add-port", behavioralBridge, "nico-vxlan0",
		"--", "set", "interface", "nico-vxlan0", "type=vxlan",
		"options:local_ip=10.120.0.21", "options:remote_ip=10.120.0.22",
		"options:key=62051", "external_ids:nico-vlan=0"); err != nil {
		t.Fatal(err)
	}
	want := []recordedCommand{
		{executable: "ip", arguments: []string{"link", "add", "nico-vxlan0", "type", "vxlan", "id", "62051", "local", "10.120.0.21", "dstport", "4789", "dev", fabricPort}},
		{executable: "ip", arguments: []string{"link", "set", "dev", "nico-vxlan0", "up"}},
		{executable: "ovs-vsctl", arguments: []string{"--may-exist", "add-port", behavioralBridge, "nico-vxlan0", "--", "set", "interface", "nico-vxlan0", "type=system", "external_ids:nico-vlan=0"}},
		{executable: "bridge", arguments: []string{"fdb", "append", "00:00:00:00:00:00", "dev", "nico-vxlan0", "dst", "10.120.0.22"}},
	}
	if !reflect.DeepEqual(delegate.commands, want) {
		t.Fatalf("delegate commands = %#v, want %#v", delegate.commands, want)
	}
}

func TestDPFRunnerAddsSecondPeerToMultipointKernelVXLAN(t *testing.T) {
	delegate := &recordingRunner{}
	runner := dpfRunner{delegate: delegate, linkExists: func(string) (bool, error) { return true, nil }}

	_, err := runner.Run(t.Context(), "ovs-vsctl",
		"--may-exist", "add-port", behavioralBridge, "nico-vxlan0-1",
		"--", "set", "interface", "nico-vxlan0-1", "type=vxlan",
		"options:local_ip=10.120.0.21", "options:remote_ip=10.120.0.23",
		"options:key=62051", "external_ids:nico-vlan=0")
	if err != nil {
		t.Fatal(err)
	}
	want := []recordedCommand{{
		executable: "bridge", arguments: []string{"fdb", "append", "00:00:00:00:00:00", "dev", "nico-vxlan0", "dst", "10.120.0.23"},
	}}
	if !reflect.DeepEqual(delegate.commands, want) {
		t.Fatalf("delegate commands = %#v, want %#v", delegate.commands, want)
	}
}

func TestDPFRunnerCollapsesFullMeshOutputOntoMultipointTunnel(t *testing.T) {
	delegate := &recordingRunner{}
	runner := dpfRunner{delegate: delegate}
	flow := "priority=100,in_port=" + hostPort + ",actions=output:nico-vxlan0,output:nico-vxlan0-1"

	if _, err := runner.Run(t.Context(), "ovs-ofctl", "add-flow", behavioralBridge, flow); err != nil {
		t.Fatal(err)
	}
	last := delegate.commands[len(delegate.commands)-1]
	want := recordedCommand{executable: "ovs-ofctl", arguments: []string{
		"add-flow", behavioralBridge, "priority=100,in_port=host0,actions=output:nico-vxlan0",
	}}
	if !reflect.DeepEqual(last, want) {
		t.Fatalf("last delegate command = %#v, want %#v", last, want)
	}

	before := len(delegate.commands)
	if _, err := runner.Run(t.Context(), "ovs-ofctl", "add-flow", behavioralBridge,
		"priority=100,in_port=nico-vxlan0-1,actions=output:host0"); err != nil {
		t.Fatal(err)
	}
	if len(delegate.commands) != before {
		t.Fatalf("synthetic peer input flow reached delegate: %#v", delegate.commands[before:])
	}
}

func TestRoutedDPFDataplaneInstallsGatewayAndHostDeliveryFlows(t *testing.T) {
	delegate := &recordingDataplane{}
	runner := &recordingRunner{result: func(command recordedCommand) (string, error) {
		if command.executable == "ovs-vsctl" && reflect.DeepEqual(command.arguments, []string{"list-ports", behavioralBridge}) {
			return "host0\nnico-vxlan0\npf0hpf_if\n", nil
		}
		return "", nil
	}}
	dataplane := routedDPFDataplane{
		delegate: delegate, runner: runner,
		gatewayMAC: "52:54:00:21:00:21", hostPeerMAC: "52:54:00:21:00:11",
	}
	projection := &nvue.Projection{
		VNI: 62051, HostGateway: "10.123.0.0", HostAddress: "10.123.0.1",
	}

	if err := dataplane.Apply(t.Context(), projection); err != nil {
		t.Fatal(err)
	}
	if delegate.projection != projection {
		t.Fatalf("delegate projection = %#v, want %#v", delegate.projection, projection)
	}
	want := []recordedCommand{
		{executable: "ovs-vsctl", arguments: []string{"list-ports", behavioralBridge}},
		{executable: "ovs-ofctl", arguments: []string{"add-flow", behavioralBridge, "priority=210,in_port=host0,arp,arp_op=1,arp_tpa=10.123.0.0,actions=move:NXM_OF_ETH_SRC[]->NXM_OF_ETH_DST[],set_field:52:54:00:21:00:21->eth_src,load:0x2->NXM_OF_ARP_OP[],move:NXM_NX_ARP_SHA[]->NXM_NX_ARP_THA[],move:NXM_OF_ARP_SPA[]->NXM_OF_ARP_TPA[],set_field:52:54:00:21:00:21->arp_sha,set_field:10.123.0.0->arp_spa,IN_PORT"}},
		{executable: "ovs-ofctl", arguments: []string{"add-flow", behavioralBridge, "priority=195,in_port=host0,ip,nw_dst=10.123.0.0,actions=output:pf0hpf_if"}},
		{executable: "ovs-ofctl", arguments: []string{"add-flow", behavioralBridge, "priority=195,in_port=nico-vxlan0,ip,nw_dst=10.123.0.1,actions=dec_ttl,mod_dl_dst:52:54:00:21:00:11,output:host0"}},
	}
	if !reflect.DeepEqual(runner.commands, want) {
		t.Fatalf("runner commands = %#v, want %#v", runner.commands, want)
	}
}

func TestHardwareMACRejectsMissingOrMulticastAddress(t *testing.T) {
	for _, value := range []string{"", "not-a-mac", "01:00:5e:00:00:01"} {
		_, err := hardwareMAC(func(string) string { return value }, "DPU_HOST_PEER_MAC")
		if err == nil || err.Error() != "DPU_HOST_PEER_MAC must be a unicast MAC address" {
			t.Fatalf("hardwareMAC(%q) error = %v", value, err)
		}
	}
}
