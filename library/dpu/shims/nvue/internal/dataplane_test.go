// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nvue

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestExtractDataplaneUsesHostPFVLANAndMatchingVNI(t *testing.T) {
	config := decodeObject(t, `{
		"bridge":{"domain":{"br_default":{"vlan":{"101":{"vni":{"5001":{}}}}}}},
		"interface":{"pf0hpf_if":{"bridge":{"domain":{"br_default":{"access":101}}}}}
	}`)
	projection, err := ExtractDataplane(config)
	if err != nil {
		t.Fatal(err)
	}
	if projection == nil || projection.VLAN != 101 || projection.VNI != 5001 {
		t.Fatalf("unexpected projection: %+v", projection)
	}
}

func TestExtractDataplaneRejectsAmbiguousVNI(t *testing.T) {
	config := decodeObject(t, `{
		"bridge":{"domain":{"br_default":{"vlan":{"101":{"vni":{"5001":{},"5002":{}}}}}}},
		"interface":{"pf0hpf_if":{"bridge":{"domain":{"br_default":{"access":101}}}}}
	}`)
	_, err := ExtractDataplane(config)
	if err == nil || err.Error() != "host access VLAN must map to exactly one VNI" {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestExtractDataplaneUsesRoutedHostVRFEVPNVNI(t *testing.T) {
	config := decodeObject(t, `{
		"bridge":null,
		"interface":{"pf0hpf_if":{"ip":{"address":{"10.123.0.8/31":{}},"vrf":"vpc_60054"},"type":"swp"}},
		"vrf":{"vpc_60054":{"evpn":{"enable":"on","vni":{"60054":{}}}}}
	}`)
	projection, err := ExtractDataplane(config)
	if err != nil {
		t.Fatal(err)
	}
	if projection == nil || projection.VLAN != 0 || projection.VNI != 60054 ||
		projection.HostGateway != "10.123.0.8" || projection.HostAddress != "10.123.0.9" {
		t.Fatalf("unexpected routed projection: %+v", projection)
	}
}

func TestExtractDataplaneRejectsRoutedHostWithoutSingleIPv4Peer(t *testing.T) {
	for _, source := range []string{
		`{
			"interface":{"pf0hpf_if":{"ip":{"address":{"169.254.169.252/30":{}},"vrf":"vpc_60054"}}},
			"vrf":{"vpc_60054":{"evpn":{"vni":{"60054":{}}}}}
		}`,
		`{
			"interface":{"pf0hpf_if":{"ip":{"address":{"10.123.0.8/31":{},"10.123.0.10/31":{}},"vrf":"vpc_60054"}}},
			"vrf":{"vpc_60054":{"evpn":{"vni":{"60054":{}}}}}
		}`,
	} {
		_, err := ExtractDataplane(decodeObject(t, source))
		if err == nil || err.Error() != "host routed interface must have exactly one IPv4 /31 address" {
			t.Fatalf("ExtractDataplane() error = %v", err)
		}
	}
}

func TestOVSDataplaneAppliesFailClosedVXLANProjection(t *testing.T) {
	config, err := ConfigFromEnvironment(func(name string) string { return validEnvironment()[name] })
	if err != nil {
		t.Fatal(err)
	}
	runner := &recordingRunner{}
	dataplane := OVSDataplane{Config: config, Runner: runner}
	projection, err := ExtractDataplane(decodeObject(t, `{
		"bridge":{"domain":{"br_default":{"vlan":{"101":{"vni":{"5001":{}}}}}}},
		"interface":{"pf0hpf_if":{"bridge":{"domain":{"br_default":{"access":101}}}}}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := dataplane.Apply(t.Context(), projection); err != nil {
		t.Fatal(err)
	}
	commands := strings.Join(runner.commands, "\n")
	for _, expected := range []string{
		"ovs-vsctl set bridge br-vpc fail_mode=secure stp_enable=false",
		"ovs-vsctl --may-exist add-port br-vpc pf0hpf_if -- set interface pf0hpf_if type=internal",
		"type=vxlan options:local_ip=10.120.0.21 options:remote_ip=10.120.0.22 options:key=5001",
		"external_ids:nico-vlan=101",
		"ovs-ofctl add-flow br-vpc priority=200,in_port=host0,udp,tp_src=68,tp_dst=67,actions=output:pf0hpf_if",
		"ovs-ofctl add-flow br-vpc priority=200,in_port=pf0hpf_if,udp,tp_src=67,tp_dst=68,actions=output:host0",
		"ovs-ofctl add-flow br-vpc priority=100,in_port=host0,actions=output:nico-vxlan0",
		"ovs-ofctl add-flow br-vpc priority=100,in_port=nico-vxlan0,actions=output:host0",
		"ovs-ofctl add-flow br-vpc priority=0,actions=drop",
	} {
		if !strings.Contains(commands, expected) {
			t.Fatalf("OVS commands are missing %q:\n%s", expected, commands)
		}
	}
}

func TestOVSDataplaneBuildsFullMeshVXLANPorts(t *testing.T) {
	environment := validEnvironment()
	environment["DPU_FABRIC_PEER_IPS"] = "10.120.0.22,10.120.0.23"
	config, err := ConfigFromEnvironment(func(name string) string { return environment[name] })
	if err != nil {
		t.Fatal(err)
	}
	runner := &recordingRunner{result: func(command string) (string, error) {
		if command == "ovs-vsctl list-ports br-vpc" {
			return "host0\nnico-vxlan0\n", nil
		}
		return "", nil
	}}
	projection, err := ExtractDataplane(decodeObject(t, `{
		"bridge":{"domain":{"br_default":{"vlan":{"101":{"vni":{"5001":{}}}}}}},
		"interface":{"pf0hpf_if":{"bridge":{"domain":{"br_default":{"access":101}}}}}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := (OVSDataplane{Config: config, Runner: runner}).Apply(t.Context(), projection); err != nil {
		t.Fatal(err)
	}
	commands := strings.Join(runner.commands, "\n")
	for _, expected := range []string{
		"ovs-vsctl --may-exist add-port br-vpc host0",
		"ovs-vsctl --if-exists del-port br-vpc nico-vxlan0",
		"add-port br-vpc nico-vxlan0 -- set interface nico-vxlan0 type=vxlan options:local_ip=10.120.0.21 options:remote_ip=10.120.0.22",
		"add-port br-vpc nico-vxlan0-1 -- set interface nico-vxlan0-1 type=vxlan options:local_ip=10.120.0.21 options:remote_ip=10.120.0.23",
		"priority=100,in_port=host0,actions=output:nico-vxlan0,output:nico-vxlan0-1",
		"priority=100,in_port=nico-vxlan0,actions=output:host0",
		"priority=100,in_port=nico-vxlan0-1,actions=output:host0",
	} {
		if !strings.Contains(commands, expected) {
			t.Fatalf("OVS commands are missing %q:\n%s", expected, commands)
		}
	}
}

func decodeObject(t *testing.T, source string) map[string]any {
	t.Helper()
	decoder := json.NewDecoder(strings.NewReader(source))
	decoder.UseNumber()
	var result map[string]any
	if err := decoder.Decode(&result); err != nil {
		t.Fatal(err)
	}
	return result
}

type recordingRunner struct {
	commands []string
	result   func(string) (string, error)
}

func (r *recordingRunner) Run(_ context.Context, name string, arguments ...string) (string, error) {
	command := strings.Join(append([]string{name}, arguments...), " ")
	r.commands = append(r.commands, command)
	if r.result != nil {
		return r.result(command)
	}
	return "", nil
}
