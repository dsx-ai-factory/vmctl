// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package packet

import (
	"github.com/nvidia-dev/vmctl/pkg/device"
	"testing"
)

type snapshotPeers struct{ peers }

func (p *snapshotPeers) List() []device.PeerInfo { return append([]device.PeerInfo(nil), p.members...) }
func (p *snapshotPeers) AppendPeers(dst []device.PeerInfo) []device.PeerInfo {
	return append(dst, p.members...)
}

func TestDispatcherSnapshotAllocationAndConnectionChanges(t *testing.T) {
	p := &snapshotPeers{peers: peers{members: []device.PeerInfo{{ID: "host", Port: "host", Connected: true}}}}
	f := NewFunctions(p)
	f.SetDispatcher(&notificationCount{})
	n := &notificationCount{}
	f.active[1] = true
	f.notifiers[1] = n
	if a := testing.AllocsPerRun(1000, func() { f.Dispatch() }); a != 0 {
		t.Fatalf("idle dispatch: %g allocations", a)
	}
	before := n.calls
	for i, connected := range []bool{false, true, false} {
		p.members[0].Connected = connected
		f.Dispatch()
		if n.calls != before+i+1 {
			t.Fatal("connection transition did not wake child")
		}
		f.Dispatch()
		if n.calls != before+i+1 {
			t.Fatal("unchanged connection spuriously woke child")
		}
	}
}
