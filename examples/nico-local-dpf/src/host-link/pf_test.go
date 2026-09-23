// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"strings"
	"testing"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
)

const wireInventory = `[{"ifname":"host0","mtu":9000,"address":"52:54:00:21:00:21","ifindex":4}]`

func pfRunner(inventory string, calls *[]string) outputRunner {
	return func(name string, args ...string) ([]byte, error) {
		line := name + " " + strings.Join(args, " ")
		*calls = append(*calls, line)
		if line == "ip -j -d address show" {
			return []byte(inventory), nil
		}
		if strings.HasPrefix(line, "tc -j qdisc") {
			return []byte(`[{"kind":"clsact"}]`), nil
		}
		return nil, nil
	}
}

func TestPFHasSeparateReceiveEndpointAndReservedChannelGuard(t *testing.T) {
	var calls []string
	if err := configurePF(pfRunner(wireInventory, &calls)); err != nil {
		t.Fatal(err)
	}
	all := strings.Join(calls, "\n")
	for _, want := range []string{
		"ip link add hostpf0 mtu 9004 type veth peer name pfl0 mtu 9004",
		"ip link set dev hostpf0 alias nico-host-link:host0:pf0",
		"ip link set dev pfl0 alias nico-host-link:host0:pf0",
		"ip link set dev hostpf0 mtu 9004 addrgenmode none up",
		"ethtool -K hostpf0 tx off gro off gso off tso off",
		"tc filter replace dev host0 ingress protocol 802.1ad pref 33000 handle 1 basic match meta(vlan mask 0x0f00 eq 0x0800) action drop",
		"tc filter replace dev host0 ingress protocol all pref 33001 handle 1 flower skip_hw action mirred egress redirect dev pfl0",
		"tc filter replace dev pfl0 ingress protocol all pref 1 handle 1 flower skip_hw action mirred egress redirect dev host0",
		"ip link set dev host0 promisc on",
	} {
		if !strings.Contains(all, want) {
			t.Fatalf("missing %q in %s", want, all)
		}
	}
	for _, forbidden := range []string{"qdisc add", "qdisc replace", "filter del", "ip route", "ip address", "dev host0 mtu", "dev host0 address", "ovs-"} {
		if strings.Contains(all, forbidden) {
			t.Fatalf("PF transport changed other owners' state: %s", all)
		}
	}
	if strings.Index(all, "pref 33000") > strings.Index(all, "pref 33001") {
		t.Fatal("PF forwarding enabled before VF guard")
	}
}

func TestPFRestoreKeepsTheOwnedPair(t *testing.T) {
	var calls []string
	err := configurePF(pfRunner(`[
		{"ifname":"host0","mtu":1500,"address":"52:54:00:21:00:21","ifindex":4},
		{"ifname":"hostpf0","ifalias":"nico-host-link:host0:pf0","ifindex":5,"link":"pfl0","linkinfo":{"info_kind":"veth"}},
		{"ifname":"pfl0","ifalias":"nico-host-link:host0:pf0","ifindex":6,"link":"hostpf0","linkinfo":{"info_kind":"veth"}}
	]`, &calls))
	if err != nil {
		t.Fatal(err)
	}
	all := strings.Join(calls, "\n")
	if strings.Contains(all, "link add") || strings.Contains(all, " alias ") || !strings.Contains(all, "hostpf0 mtu 1504") {
		t.Fatalf("restore replaced the PF pair or ignored wire MTU: %s", all)
	}
}

func TestPFConflictsRefusedBeforeMutation(t *testing.T) {
	for _, inventory := range []string{
		`[]`,
		`[{"ifname":"host0","mtu":1200,"address":"52:54:00:21:00:21"}]`,
		`[{"ifname":"host0","mtu":1500,"address":"52:54:00:21:00:21","addr_info":[{"scope":"global"}]}]`,
		strings.TrimSuffix(wireInventory, "]") + `,{"ifname":"hostpf0"}]`,
		strings.TrimSuffix(wireInventory, "]") + `,{"ifname":"hostpf0"},{"ifname":"pfl0"}]`,
		strings.TrimSuffix(wireInventory, "]") + `,
		{"ifname":"hostpf0","ifalias":"nico-host-link:host0:pf0","ifindex":5,"link_index":7,"linkinfo":{"info_kind":"veth"}},
		{"ifname":"pfl0","ifalias":"nico-host-link:host0:pf0","ifindex":6,"link_index":5,"linkinfo":{"info_kind":"veth"}}]`,
	} {
		var calls []string
		err := configurePF(pfRunner(inventory, &calls))
		if !diagnostic.IsCode(err, diagnostic.CodeInvalidInput) || len(calls) != 1 {
			t.Fatalf("unsafe restore: %s: %v %v", inventory, err, calls)
		}
		const want = "Invalid modeled PF hardware\n  hint: Require an unaddressed host0 wire with MTU >= 1280 and either no PF links or the owned hostpf0/pfl0 veth pair. Inspect existing links before retrying."
		if err.Error() != want {
			t.Fatalf("diagnostic = %q", err.Error())
		}
	}
}

func TestPFFailuresAreTerminalAndPreserveCause(t *testing.T) {
	var calls []string
	if err := configurePF(pfRunner(wireInventory, &calls)); err != nil {
		t.Fatal(err)
	}
	want := errors.New("hardware unavailable")
	for failAt := range calls {
		var got []string
		recorder := pfRunner(wireInventory, &got)
		err := configurePF(func(name string, args ...string) ([]byte, error) {
			if len(got) == failAt {
				return nil, want
			}
			return recorder(name, args...)
		})
		if !errors.Is(err, want) || len(got) != failAt {
			t.Fatalf("step %d: %v %v", failAt, err, got)
		}
	}
	for _, output := range []string{"not json", "["} {
		err := configurePF(func(string, ...string) ([]byte, error) { return []byte(output), nil })
		if !diagnostic.IsCode(err, diagnostic.CodeUnavailable) || !strings.HasPrefix(err.Error(), "Cannot decode PF interface inventory\n  system error:") {
			t.Fatal(err)
		}
	}
}

func TestPFSetupFailureDoesNotAttachOVSOrMarkReady(t *testing.T) {
	want := errors.New("PF transport failed")
	err := run(func(name string, args ...string) error {
		if name != "ethtool" {
			t.Fatalf("OVS setup continued after PF failure: %s %v", name, args)
		}
		return nil
	}, func() error { t.Fatal("failed PF marked ready"); return nil }, func() error { return want })
	if !errors.Is(err, want) {
		t.Fatal(err)
	}
}
