// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"github.com/nvidia-dev/vmctl/pkg/device"
	"testing"
)

type reusableHostPeers struct{ *hostFunctionPeers }

func (p reusableHostPeers) AppendPeers(dst []device.PeerInfo) []device.PeerInfo {
	return append(dst, device.PeerInfo{ID: p.remote.id, Port: p.remote.role, Connected: p.connected})
}

func TestHostPeerSnapshotAllocationAndReconnect(t *testing.T) {
	host, dpu, hp, dp := hostFunctionPair(t)
	host.hostFunctions.peers = reusableHostPeers{hp}
	dpu.hostFunctions.peers = reusableHostPeers{dp}
	exchangeHostFunctions(t, host, dpu, 8)
	for _, m := range []*Model{host, dpu} {
		if a := testing.AllocsPerRun(1000, func() {
			if err := m.handleHostFunctions(); err != nil {
				t.Fatal(err)
			}
		}); a != 0 {
			t.Errorf("embedded=%v: %g allocations per idle poll", m.embedded, a)
		}
	}
	hp.connected = false
	if err := host.handleHostFunctions(); err != nil {
		t.Fatal(err)
	}
	if host.hostFunctions.connected {
		t.Fatal("missed disconnect")
	}
	hp.connected = true
	exchangeHostFunctions(t, host, dpu, 8)
	if !host.hostFunctions.connected || host.hostFunctions.hello {
		t.Fatal("reconnect did not complete handshake")
	}
}
