// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"strconv"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
)

const (
	pfEndpoint = "hostpf0"
	pfPeer     = "pfl0"
	pfOwner    = "nico-host-link:host0:pf0"
)

type outputRunner func(string, ...string) ([]byte, error)

// configurePF separates the PF receive queue from the shared PCI transport.
// AF_PACKET sockets (including userspace OVS) receive a copy BEFORE ingress
// tc. OVS must therefore open hostpf0, never the raw host0 wire. This is only
// Ethernet demultiplexing: DPF/HBN continue to own switching and tenant L3.
func configurePF(command outputRunner) error {
	data, err := command("ip", "-j", "-d", "address", "show")
	if err != nil {
		return err
	}
	var links []struct {
		Name     string `json:"ifname"`
		Alias    string `json:"ifalias"`
		Address  string `json:"address"`
		Index    int    `json:"ifindex"`
		Peer     int    `json:"link_index"`
		PeerName string `json:"link"`
		MTU      int    `json:"mtu"`
		Info     struct {
			Kind string `json:"info_kind"`
		} `json:"linkinfo"`
		Addresses []struct {
			Scope string `json:"scope"`
		} `json:"addr_info"`
	}
	if err := json.Unmarshal(data, &links); err != nil {
		return pfFailure("Cannot decode PF interface inventory", err)
	}
	indices := make(map[string]int)
	for i, link := range links {
		indices[link.Name] = i
	}
	w, wireExists := indices["host0"]
	if !wireExists || links[w].MTU < 1280 || links[w].Address == "" {
		return invalidPF()
	}
	for _, address := range links[w].Addresses {
		if address.Scope == "global" {
			return invalidPF()
		}
	}
	e, endpointExists := indices[pfEndpoint]
	p, peerExists := indices[pfPeer]
	if endpointExists != peerExists {
		return invalidPF()
	}
	if endpointExists {
		for _, i := range []int{e, p} {
			if links[i].Peer == 0 && links[i].PeerName != "" {
				if j, ok := indices[links[i].PeerName]; ok {
					links[i].Peer = links[j].Index
				}
			}
			if links[i].Alias != pfOwner || links[i].Info.Kind != "veth" || links[i].Index == 0 {
				return invalidPF()
			}
		}
		if links[e].Peer != links[p].Index || links[p].Peer != links[e].Index || links[e].Index == links[p].Index {
			return invalidPF()
		}
	}
	// AF_PACKET's extra VLAN allowance accepts only ETH_P_8021Q, not
	// 802.1ad (net/packet/af_packet.c: packet_extra_vlan_len_allowed).
	// Give this internal receive queue four bytes of frame headroom so
	// userspace OVS can send a full-size S-tagged frame. The actual wire and
	// tenant endpoints keep their original L3 MTU; no tag is rewritten.
	mtu := strconv.Itoa(links[w].MTU + 4)
	if !endpointExists {
		// Give the endpoint its own MAC. The raw wire's MAC identifies the
		// virtio device to udev; reusing it could match that device's .link rule.
		if _, err := command("ip", "link", "add", pfEndpoint, "mtu", mtu,
			"type", "veth", "peer", "name", pfPeer, "mtu", mtu); err != nil {
			return err
		}
		for _, name := range []string{pfEndpoint, pfPeer} {
			if _, err := command("ip", "link", "set", "dev", name, "alias", pfOwner); err != nil {
				return err
			}
		}
	}
	for _, name := range []string{pfEndpoint, pfPeer} {
		if _, err := command("ip", "link", "set", "dev", name, "mtu", mtu, "addrgenmode", "none", "up"); err != nil {
			return err
		}
		if _, err := command("ethtool", "-K", name, "tx", "off", "gro", "off", "gso", "off", "tso", "off"); err != nil {
			return err
		}
	}
	for _, name := range []string{"host0", pfPeer} {
		data, err := command("tc", "-j", "qdisc", "show", "dev", name)
		if err != nil {
			return err
		}
		var qdiscs []struct {
			Kind string `json:"kind"`
		}
		if err := json.Unmarshal(data, &qdiscs); err != nil {
			return pfFailure("Cannot decode PF traffic-control inventory", err)
		}
		found := false
		for _, qdisc := range qdiscs {
			found = found || qdisc.Kind == "clsact" || qdisc.Kind == "ingress"
		}
		if !found {
			if _, err := command("tc", "qdisc", "add", "dev", name, "clsact"); err != nil {
				return err
			}
		}
	}
	// Active VF filters have priorities 32000..32255. Reject the remaining
	// reserved hardware channels before delivering ordinary Ethernet to PF0.
	// Mask only the VID, not PCP/DEI. Ordinary 802.1Q tenant tags and 802.1ad
	// tags outside 2048..2303 are transparent. Never flush other tc owners.
	if _, err := command("tc", "filter", "replace", "dev", "host0", "ingress", "protocol", "802.1ad", "pref", "33000",
		"handle", "1", "basic", "match", "meta(vlan mask 0x0f00 eq 0x0800)", "action", "drop"); err != nil {
		return err
	}
	if _, err := command("tc", "filter", "replace", "dev", "host0", "ingress", "protocol", "all", "pref", "33001",
		"handle", "1", "flower", "skip_hw", "action", "mirred", "egress", "redirect", "dev", pfPeer); err != nil {
		return err
	}
	if _, err := command("tc", "filter", "replace", "dev", pfPeer, "ingress", "protocol", "all", "pref", "1",
		"handle", "1", "flower", "skip_hw", "action", "mirred", "egress", "redirect", "dev", "host0"); err != nil {
		return err
	}
	_, err = command("ip", "link", "set", "dev", "host0", "promisc", "on")
	return err
}

func invalidPF() error {
	return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "Invalid modeled PF hardware",
		Hint: "Require an unaddressed host0 wire with MTU >= 1280 and either no PF links or the owned hostpf0/pfl0 veth pair. Inspect existing links before retrying."}
}

func pfFailure(summary string, cause error) error {
	return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: summary, Cause: cause}
}
