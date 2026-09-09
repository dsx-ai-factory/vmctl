// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"reflect"
	"testing"
)

type recordedCommand struct {
	executable string
	arguments  []string
}

type recordingRunner struct {
	commands []recordedCommand
	err      error
}

func (r *recordingRunner) Run(_ context.Context, executable string, arguments ...string) (string, error) {
	r.commands = append(r.commands, recordedCommand{executable: executable, arguments: arguments})
	return "", r.err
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
