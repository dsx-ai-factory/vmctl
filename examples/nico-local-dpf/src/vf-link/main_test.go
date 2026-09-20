// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
)

func TestChannelsAreDistinctAndSymmetric(t *testing.T) {
	seen := map[int]bool{}
	for pf := 0; pf < 2; pf++ {
		for vf := 0; vf < 128; vf++ {
			h := config{side: "host", pf: pf, vf: vf}
			d := config{side: "dpu", pf: pf, vf: vf}
			if seen[h.channel()] || h.channel() != d.channel() || h.endpoint() == d.endpoint() {
				t.Fatalf("ambiguous hardware channel: %#v", h)
			}
			seen[h.channel()] = true
		}
	}
}

func recordRunner(inventory string, calls *[]string) runner {
	return func(name string, args ...string) ([]byte, error) {
		line := name + " " + strings.Join(args, " ")
		*calls = append(*calls, line)
		if line == "ip -j -d link show" {
			return []byte(inventory), nil
		}
		if strings.HasPrefix(line, "tc -j qdisc") {
			return []byte(`[{"kind":"clsact"}]`), nil
		}
		return nil, nil
	}
}

func TestEthernetTransportDoesNotProgramTenantPolicy(t *testing.T) {
	c := config{side: "host", wire: "wire0", pf: 0, vf: 3, mtu: 1500}
	var calls []string
	if err := configure(c, recordRunner(`[{"ifname":"wire0","mtu":9000}]`, &calls)); err != nil {
		t.Fatal(err)
	}
	all := strings.Join(calls, "\n")
	for _, want := range []string{
		"enp8s0f0v3 mtu 1500 type veth",
		"protocol 802.1ad pref 32003 handle 1 flower skip_hw vlan_id 2051 action vlan pop action mirred egress redirect dev vfl0v3",
		"action vlan push protocol 802.1ad id 2051 action mirred egress redirect dev wire0",
		"protocol all pref 1 handle 1 flower skip_hw action vlan push",
		"ethtool -K enp8s0f0v3 tx off gro off gso off tso off",
		"ip link set dev vfl0v3 alias nico-vf-link:host:wire0:0:3",
		"ip link set dev enp8s0f0v3 alias nico-vf-link:host:wire0:0:3",
		"ip link set dev wire0 promisc on",
	} {
		if !strings.Contains(all, want) {
			t.Fatalf("missing %q in %s", want, all)
		}
	}
	for _, forbidden := range []string{"ovs-", "ip route", "ip addr", "qdisc add", "qdisc replace", "ip link set dev wire0 mtu", "ip link set dev wire0 address"} {
		if strings.Contains(all, forbidden) {
			t.Fatalf("transport changed native policy/state: %s", all)
		}
	}
}

func TestCNIMoveDoesNotRecreateEndpointOrResetMTU(t *testing.T) {
	c := config{side: "host", wire: "wire0", pf: 0, vf: 3, mtu: 1500}
	var calls []string
	if err := configure(c, recordRunner(`[
		{"ifname":"wire0","mtu":9000},
		{"ifname":"vfl0v3","ifalias":"nico-vf-link:host:wire0:0:3","ifindex":7,"link_index":8,"linkinfo":{"info_kind":"veth"}}
	]`, &calls)); err != nil {
		t.Fatal(err)
	}
	all := strings.Join(calls, "\n")
	if strings.Contains(all, "enp8s0f0v3") || strings.Contains(all, " mtu ") || strings.Contains(all, "link add") {
		t.Fatalf("CNI-owned endpoint was changed or duplicated: %s", all)
	}
}

func TestRestorePeerNamesAfterNamespaceReturn(t *testing.T) {
	// Actual iproute2 output uses "link" (a name) for a same-namespace
	// peer, but "link_index" when the peer is in another namespace.
	var calls []string
	err := configure(config{side: "host", wire: "wire0", pf: 0, vf: 3, mtu: 1500}, recordRunner(`[
		{"ifname":"wire0","mtu":9000},
		{"ifname":"enp8s0f0v3","ifalias":"nico-vf-link:host:wire0:0:3","ifindex":4,"link":"vfl0v3","linkinfo":{"info_kind":"veth"}},
		{"ifname":"vfl0v3","ifalias":"nico-vf-link:host:wire0:0:3","ifindex":3,"link":"enp8s0f0v3","linkinfo":{"info_kind":"veth"}}
	]`, &calls))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.Join(calls, "\n"), "link add") {
		t.Fatal("restoring a returned VF recreated the pair")
	}
}

func TestConflictsAndInsufficientMTUFailBeforeMutation(t *testing.T) {
	for _, inventory := range []string{
		`[]`,
		`[{"ifname":"wire0","mtu":1499}]`,
		`[{"ifname":"wire0","mtu":9000},{"ifname":"enp8s0f0v3"}]`,
		`[{"ifname":"wire0","mtu":9000},{"ifname":"vfl0v3","ifalias":"someone-else"}]`,
	} {
		var calls []string
		err := configure(config{side: "host", wire: "wire0", pf: 0, vf: 3, mtu: 1500}, recordRunner(inventory, &calls))
		if !diagnostic.IsCode(err, diagnostic.CodeInvalidInput) || len(calls) != 1 {
			t.Fatalf("unsafe configuration proceeded: %v, %v", err, calls)
		}
	}
}

func TestVLANTransportDoesNotSubtractFromLayer3MTU(t *testing.T) {
	var calls []string
	err := configure(config{side: "host", wire: "wire0", pf: 0, vf: 3, mtu: 1500},
		recordRunner(`[{"ifname":"wire0","mtu":1500}]`, &calls))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(calls, "\n"), "peer name vfl0v3 mtu 1500") {
		t.Fatalf("VLAN transport reduced the private peer's L3 MTU: %v", calls)
	}
}

func TestInsufficientMTUDiagnostic(t *testing.T) {
	var calls []string
	err := configure(config{side: "host", wire: "wire0", pf: 0, vf: 3, mtu: 1500},
		recordRunner(`[{"ifname":"wire0","mtu":1499}]`, &calls))
	want := "Invalid VF hardware configuration\n  hint: The wire must exist and its MTU must be at least the initial VF MTU."
	if err == nil || err.Error() != want {
		t.Fatalf("diagnostic = %v; want %q", err, want)
	}
}

func TestInvalidArguments(t *testing.T) {
	for _, args := range [][]string{
		nil,
		{"--side", "host", "--wire", "../wire", "--pf", "0", "--vf", "3"},
		{"--side", "host", "--wire", "wire0", "--pf", "2", "--vf", "3"},
		{"--side", "host", "--wire", "wire0", "--pf", "0", "--vf", "128"},
		{"--side", "host", "--wire", "wire0", "--pf", "0", "--vf", "3", "--sysfs-root", "/"},
	} {
		if _, err := parse(args); !diagnostic.IsCode(err, diagnostic.CodeInvalidInput) {
			t.Fatalf("parse(%v) = %v", args, err)
		}
	}
}

func TestCommandFailurePreservedAndTerminal(t *testing.T) {
	want := errors.New("permission denied")
	err := configure(config{}, func(string, ...string) ([]byte, error) { return nil, want })
	if !errors.Is(err, want) {
		t.Fatal(err)
	}
	d := failure("Cannot configure VF hardware", "tc", want)
	if !errors.Is(d, want) || d.Error() != "Cannot configure VF hardware\n  hardware item: tc\n  system error: permission denied" {
		t.Fatal(d)
	}
}

func TestRepresentorUsesRealNetdevAndNativeDiscoveryAttributes(t *testing.T) {
	root := t.TempDir()
	c := config{side: "dpu", sysfs: filepath.Join(root, "modeled"), pf: 1, vf: 3}
	netRoot := filepath.Join(root, "net")
	if err := os.MkdirAll(filepath.Join(netRoot, c.endpoint()), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(netRoot, c.endpoint(), "ifindex"), []byte("72\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var mounted bool
	if err := representor(c, netRoot, func(source, target string) error {
		mounted = true
		if source != filepath.Join(c.sysfs, "net", "pf1vf3") || target != filepath.Join(netRoot, "pf1vf3") {
			t.Fatalf("wrong mount: %s -> %s", source, target)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"phys_port_name": "c1pf1vf3\n", "phys_switch_id": "020000000001\n", "ifindex": "72\n"} {
		got, err := os.ReadFile(filepath.Join(c.sysfs, "net", c.endpoint(), name))
		if err != nil || string(got) != want {
			t.Fatalf("%s = %q (%v), want %q", name, got, err, want)
		}
	}
	if !mounted {
		t.Fatal("native discovery cannot see modeled hardware")
	}
}
