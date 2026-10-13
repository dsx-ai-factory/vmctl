// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package firmware

import (
	"github.com/nvidia-dev/vmctl/devices/mlx5/control"
	"github.com/nvidia-dev/vmctl/devices/mlx5/packet"
	"github.com/nvidia-dev/vmctl/pkg/device"
	"testing"
)

// Reuse the network fixture, while providing the optional runtime capability.
type reusableTestPeer struct{ *testPeer }

func (p reusableTestPeer) AppendPeers(dst []device.PeerInfo) []device.PeerInfo {
	for _, id := range p.roster {
		if id != p.id {
			dst = append(dst, device.PeerInfo{ID: id, Port: string(id), Connected: !p.network[id].offline.Load()})
		}
	}
	return dst
}

func TestAuthorityPeerSnapshotReuse(t *testing.T) {
	network := testNetworkWithRoster("host", "dpu")
	raw := reusableTestPeer{network["dpu"]}
	authority, client, err := LocalAuthority(packet.NewRouter(raw), raw, localNotifier{})
	if err != nil {
		t.Fatal(err)
	}
	for _, peers := range []device.Peers{authority.Configuration(), client.Configuration(), AuthorityPeers(packet.NewRouter(reusableTestPeer{network["host"]}).Configuration())} {
		prefix := device.PeerInfo{ID: "prefix", Port: "dpu"}
		dst := make([]device.PeerInfo, 1, 4)
		dst[0] = prefix
		if n := testing.AllocsPerRun(1000, func() {
			dst = device.AppendPeers(peers, dst[:1])
			if dst[0] != prefix {
				t.Fatal("wrapper modified prefix")
			}
		}); n != 0 {
			t.Fatalf("snapshot: %g allocations", n)
		}
		first := peers.List()
		first[0].ID = "mutated"
		if peers.List()[0].ID == "mutated" {
			t.Fatal("List aliases returned snapshot")
		}
	}
	dst := make([]device.PeerInfo, 0, 4)
	for _, offline := range []bool{true, false, true} {
		network["host"].offline.Store(offline)
		dst = device.AppendPeers(authority.Configuration(), dst[:0])
		if len(dst) != 2 || dst[0].ID != "host" || dst[0].Connected == offline || dst[1].ID != localCaller || !dst[1].Connected {
			t.Fatalf("authority snapshot: %+v", dst)
		}
	}
}

func TestClientPeerPollingAllocationAndDisconnect(t *testing.T) {
	network := testNetworkWithRoster("host", "dpu")
	peers := AuthorityPeers(packet.NewRouter(reusableTestPeer{network["host"]}).Configuration())
	c := NewClient(peers, true)
	c.current = &control.Configuration{}
	c.current.Generation, c.current.Mode = 1, control.TrustedHost
	c.connected, c.refresh = true, false
	if n := testing.AllocsPerRun(1000, func() {
		if !c.Trusted() {
			t.Fatal("connected client lost trust")
		}
	}); n != 0 {
		t.Fatalf("client poll: %g allocations", n)
	}
	network["dpu"].offline.Store(true)
	if c.Trusted() {
		t.Fatal("disconnected client retained trust")
	}
	network["dpu"].offline.Store(false)
	if c.Trusted() {
		t.Fatal("reconnected client trusted before refresh")
	}
}
