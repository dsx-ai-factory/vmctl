// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"encoding/binary"
	"math/bits"
	"testing"
)

func sfManager(t *testing.T) (*Model, *memory) {
	t.Helper()
	m, mem := newTestModel(t)
	if err := m.DeclareSFs(); err != nil {
		t.Fatal(err)
	}
	m.SetSwitchManager(0x0200000012345678)
	m.enabled, m.initialized = true, true
	return m, mem
}

func sfRequest(function uint16, size int) []byte {
	in := make([]byte, size)
	binary.BigEndian.PutUint16(in[10:12], function)
	return in
}

func TestSFNativeLifecycleAndAuthority(t *testing.T) {
	for _, embedded := range []bool{false, true} {
		name := "pf"
		if embedded {
			name = "embedded"
		}
		t.Run(name, func(t *testing.T) { testSFNativeLifecycleAndAuthority(t, embedded) })
	}
}

func testSFNativeLifecycleAndAuthority(t *testing.T, embedded bool) {
	m, _ := sfManager(t)
	m.embedded = embedded
	const function = 0x8000
	command := sfRequest(function, 16)
	for _, step := range []struct {
		op     uint16
		status byte
	}{
		{0x104, 3}, {0x113, 0}, {0x113, 4},
	} {
		if out := firmware(t, m, step.op, command, 16); out[0] != step.status {
			t.Fatalf("command %x: %x", step.op, out)
		}
	}
	if out := firmware(t, m, 0xb0d, command, 32); out[17] != sfAllocated {
		t.Fatalf("allocated state before arming: %x", out)
	}
	in := sfRequest(function, 32)
	in[15], in[16] = 3, 0x80 // select software number and arm the state event
	binary.BigEndian.PutUint32(in[20:], 101)
	mustCommand(t, m, 0xb0e, in)
	out := firmware(t, m, 0xb0d, command, 32)
	if out[0] != 0 || out[16] != 0x80 || out[17] != 1 || binary.BigEndian.Uint32(out[20:]) != 101 {
		t.Fatalf("allocated state: %x", out)
	}
	mustCommand(t, m, 0x104, command)
	child := m.sfs[0].model
	if out := firmware(t, child, 0x113, sfRequest(0x8001, 16), 16); out[0] != 2 {
		t.Fatal("SF allocated a peer")
	}
	if out := firmware(t, child, 0x104, sfRequest(0x8001, 16), 16); out[0] != 3 {
		t.Fatal("SF activated a peer")
	}
	mustCommand(t, child, 0x104, make([]byte, 16))
	if m.sfs[0].state != 3 {
		t.Fatal("SF driver did not acquire the function")
	}
	if out := firmware(t, m, 0x114, command, 16); out[0] != 4 {
		t.Fatal("freed a function in use")
	}
	mustCommand(t, m, 0x105, command)
	if m.sfs[0].state != 4 {
		t.Fatal("missing teardown request")
	}
	mustCommand(t, child, 0x105, make([]byte, 16))
	if m.sfs[0].state != 1 {
		t.Fatal("driver detach did not return ownership")
	}
	mustCommand(t, m, 0x114, command)
	mustCommand(t, m, 0x113, command)
	if m.sfs[0].model == child || m.sfs[0].number != 0 || m.sfs[0].model.enabled {
		t.Fatal("SF reused stale driver state")
	}
	m.Reset()
	if m.sfs[0].model != nil || get(m.caps[:], "cmd_hca_cap", "max_num_sf") != MaxSFs {
		t.Fatal("reset failed to clear allocations and retain hardware capacity")
	}
}

func TestSFWindowsAndSharedInterrupts(t *testing.T) {
	m, mem := sfManager(t)
	eqn := createTestEQ(t, m)
	m.eqs[eqn].mask[0] = 1 << 15
	writeBE(t, m, 0x2040, uint32(eqn)<<24)
	arm := sfRequest(0x8001, 32)
	arm[15], arm[16] = 1, 0x80
	mustCommand(t, m, 0xb0e, arm) // arm an unallocated slot, as the PF driver does at boot
	mustCommand(t, m, 0x113, sfRequest(0x8001, 16))
	if event := mem.data[0x20000:0x20040]; event[1] != 15 || binary.BigEndian.Uint16(event[34:]) != 0x8001 {
		t.Fatalf("SF allocation event: %x", event)
	}
	if m.MSIXPending() != 8 {
		t.Fatal("state event did not interrupt the PF")
	}
	mustCommand(t, m, 0x104, sfRequest(0x8001, 16))
	if m.ReadSF(1<<20|4, 4) != 0x500 || m.ReadSF(4, 4) != 0 {
		t.Fatal("BAR2 slot does not select the active SF")
	}
	if err := m.WriteSF(1<<20|0x14, uint64(bits.ReverseBytes32(0x7000)), 4); err != nil {
		t.Fatal(err)
	}
	if m.queue != 0x1000 || m.sfs[1].model.queue != 0x7000 {
		t.Fatal("SF command queue aliases PF")
	}
	m.sfs[1].model.notifyEQ(&eventQueue{vector: 19, producer: 1, armed: true})
	if m.MSIXPending() != 1<<19 || m.MSIXPending() != 0 {
		t.Fatal("SF interrupt was not delivered exactly once through shared PCI MSI-X")
	}
}

func TestSFStateChangeBetweenQueryAndRearm(t *testing.T) {
	m, _ := sfManager(t)
	eqn := createTestEQ(t, m)
	m.eqs[eqn].mask[0] = 1 << 15
	command := sfRequest(0x8000, 16)
	mustCommand(t, m, 0x113, command)
	if out := firmware(t, m, 0xb0d, command, 32); out[17] != sfAllocated {
		t.Fatalf("query before activation: %x", out)
	}
	mustCommand(t, m, 0x104, command)
	arm := sfRequest(0x8000, 32)
	arm[15], arm[16] = 1, 0x80
	mustCommand(t, m, 0xb0e, arm)
	if m.eqs[eqn].producer != 1 {
		t.Fatal("lost state change between the driver's query and event rearm")
	}
	if out := firmware(t, m, 0xb0d, command, 32); out[17] != sfActive {
		t.Fatalf("query after activation: %x", out)
	}
	mustCommand(t, m, 0xb0e, arm)
	if m.eqs[eqn].producer != 1 {
		t.Fatal("replayed an already observed state change")
	}
}

func TestSFMalformedCommandsDoNotMutate(t *testing.T) {
	m, _ := sfManager(t)
	for _, function := range []uint16{0, 16, SFBaseID - 1, SFBaseID + MaxSFs, 0xffff} {
		if out := firmware(t, m, 0x113, sfRequest(function, 16), 16); out[0] != 3 {
			t.Fatalf("accepted SF outside aperture: %x", function)
		}
	}
	mustCommand(t, m, 0x113, sfRequest(0x8000, 16))
	for _, size := range []int{16, 31, 33} {
		if out := firmware(t, m, 0xb0e, sfRequest(0x8000, size), 16); out[0] != 0x50 {
			t.Fatalf("accepted modify length %d", size)
		}
	}
	for _, offset := range []int{2, 6, 8, 14, 17, 24} {
		in := sfRequest(0x8000, 32)
		in[15], in[16], in[offset] = 1, 0x80, 0x40
		if out := firmware(t, m, 0xb0e, in, 16); out[0] != 3 {
			t.Fatalf("accepted reserved/unsupported field at %d", offset)
		}
		if m.sfs[0].armed || m.sfs[0].number != 0 {
			t.Fatal("invalid command changed SF state")
		}
	}
}

func TestSFDeclarationAndCapacity(t *testing.T) {
	const diagnostic = "mlx5 SF windows require one declaration on an uninitialized PF"
	for _, invalid := range []string{"child", "enabled", "duplicate"} {
		m, _ := newTestModel(t)
		switch invalid {
		case "child":
			m.parent = &Model{}
		case "enabled":
			m.enabled = true
		case "duplicate":
			m.sfSupported = true
		}
		if err := m.DeclareSFs(); err == nil || err.Error() != diagnostic {
			t.Fatalf("%s: %v", invalid, err)
		}
	}
	m, _ := sfManager(t)
	const capacity = 63
	if got := get(m.caps[:], "cmd_hca_cap", "max_num_sf"); got != capacity {
		t.Fatalf("SF capacity: got %d, want %d", got, capacity)
	}
	if got := 1 << get(m.caps[:], "cmd_hca_cap", "log_max_sf"); got != 64 || SFBARSize != 64*BARSize {
		t.Fatalf("SF aperture must round up to 64 windows: got %d", got)
	}
	for i := uint16(0); i < capacity; i++ {
		mustCommand(t, m, 0x113, sfRequest(0x8000+i, 16))
		in := sfRequest(0x8000+i, 32)
		in[15] = 2
		binary.BigEndian.PutUint32(in[20:], uint32(i+1))
		mustCommand(t, m, 0xb0e, in)
	}
	if out := firmware(t, m, 0x113, sfRequest(SFBaseID+capacity, 16), 16); out[0] != 3 {
		t.Fatal("allocated SF beyond advertised capacity")
	}
	in := sfRequest(SFBaseID+capacity-1, 32)
	in[15] = 2
	binary.BigEndian.PutUint32(in[20:], 1)
	if out := firmware(t, m, 0xb0e, in, 16); out[0] != 3 || m.sfs[len(m.sfs)-1].number != capacity {
		t.Fatal("duplicate SF number overwrote another allocation")
	}
	mustCommand(t, m, 0x104, sfRequest(SFBaseID+capacity-1, 16))
	if m.ReadSF((capacity-1)*BARSize+4, 4) != 0x500 || m.ReadSF(capacity*BARSize+4, 4) != 0 {
		t.Fatal("SF BAR does not cover exactly the advertised slots")
	}
	if err := m.WriteSF(capacity*BARSize+0x14, 0xffffffff, 4); err != nil {
		t.Fatal(err)
	}
}

func TestSFDisableDiscardsPacketsBeforeReuse(t *testing.T) {
	m, _ := sfManager(t)
	command := sfRequest(0x8000, 16)
	mustCommand(t, m, 0x113, command)
	mustCommand(t, m, 0x104, command)
	child := m.sfs[0].model
	mustCommand(t, child, 0x104, make([]byte, 16))
	link := child.link.(*sfPacketLink)
	link.rx = append(link.rx, ethernetFrame())
	if !link.TryTransmit(ethernetFrame()) {
		t.Fatal("SF transmit blocked")
	}
	mustCommand(t, m, 0x105, command)
	mustCommand(t, child, 0x105, make([]byte, 16))
	mustCommand(t, m, 0x104, command)
	if len(link.rx) != 0 || len(m.pendingSwitchPackets()) != 0 {
		t.Fatal("reused SF retained packets from a previous driver")
	}
}

func TestSFVportMACAndIndependentResources(t *testing.T) {
	m, _ := sfManager(t)
	for i := uint16(0); i < 2; i++ {
		function := uint16(0x8000) + i
		mustCommand(t, m, 0x113, sfRequest(function, 16))
		in := sfRequest(function, 512)
		in[8], in[15] = 0x80, 8
		mac := []byte{2, 0x12, 0x34, 0x56, 0x78, byte(i + 1)}
		copy(in[502:508], mac)
		mustCommand(t, m, 0x755, in)
		mustCommand(t, m, 0x104, sfRequest(function, 16))
		child := m.sfs[i].model
		mustCommand(t, child, 0x104, make([]byte, 16))
		child.issi = 1
		mustCommand(t, child, 0x102, make([]byte, 32))
		out := firmware(t, child, 0x754, make([]byte, 16), 272)
		if !bytes.Equal(out[262:268], mac) {
			t.Fatalf("SF MAC: %x", out[262:268])
		}
		if id := mustCommand(t, child, 0x800, make([]byte, 16)); id != 1 {
			t.Fatal("SF PD namespace is shared")
		}
	}
	if get(m.sfs[0].model.caps[:], "cmd_hca_cap", "vhca_id") == get(m.sfs[1].model.caps[:], "cmd_hca_cap", "vhca_id") {
		t.Fatal("SF identities collide")
	}
}

func TestSFManagerSetsNodeGUIDAfterMAC(t *testing.T) {
	m, _ := sfManager(t)
	mustCommand(t, m, 0x113, sfRequest(0x8000, 16))
	in := sfRequest(0x8000, 512)
	in[8] = 0x80
	// Stock devlink sets a MAC-derived node GUID in a second vport command.
	binary.BigEndian.PutUint32(in[12:], 0x200)
	set(in[256:], "nic_vport_context", "node_guid", 0x020000fffe000101)
	mustCommand(t, m, 0x755, in)
	// A lightweight SF probe followed by devlink reload resets the child
	// HCA. The manager's configured vport identity must survive that reset.
	m.sfs[0].model.Reset()
	query := sfRequest(0x8000, 16)
	query[8] = 0x80
	out := firmware(t, m, 0x754, query, 272)
	if out[0] != 0 || get(out[16:], "nic_vport_context", "node_guid") != 0x020000fffe000101 {
		t.Fatalf("SF node GUID: %x", out)
	}
	clear(in[8:12])
	if out := firmware(t, m, 0x755, in, 16); out[0] != 3 {
		t.Fatal("SF GUID configuration changed PF identity")
	}
}

func TestSFParentQueriesAllocatedCapabilities(t *testing.T) {
	for _, embedded := range []bool{false, true} {
		m, _ := sfManager(t)
		m.embedded = embedded
		in := sfRequest(SFBaseID, 16)
		in[8] = 0x80
		if out := firmware(t, m, 0x100, in, 4112); out[0] != 3 {
			t.Fatal("unallocated SF accepted")
		}
		mustCommand(t, m, opAllocSF, sfRequest(SFBaseID, 16))
		for _, modifier := range []uint16{0, 1} {
			binary.BigEndian.PutUint16(in[6:8], modifier)
			out := firmware(t, m, 0x100, in, 4112)
			want := m.sfs[0].model.caps
			if modifier == 0 {
				want = m.sfs[0].model.maximumCaps()
			}
			if out[0] != 0 || !bytes.Equal(out[16:272], want[:]) {
				t.Fatalf("SF capabilities: %x", out[:32])
			}
		}
		in[9] = 1
		if out := firmware(t, m, 0x100, in, 4112); out[0] != 3 {
			t.Fatal("reserved bits accepted")
		}
		in[9] = 0
		mustCommand(t, m, opDeallocSF, sfRequest(SFBaseID, 16))
		if out := firmware(t, m, 0x100, in, 4112); out[0] != 3 {
			t.Fatal("deallocated SF accepted")
		}
	}
}

func TestSFDefaultMACsAreConsecutiveAndStable(t *testing.T) {
	m, _ := sfManager(t)
	m.SetMAC([6]byte{2, 0x12, 0x34, 0x56, 0x78, 0xff})
	for i := uint16(0); i < MaxSFs; i++ {
		function := uint16(SFBaseID) + i
		request := sfRequest(function, 16)
		mustCommand(t, m, opAllocSF, request)
		child := m.sfs[i].model
		want := [6]byte{2, 0x12, 0x34, 0x56, 0xf9, byte(i - 1)}
		if i == 0 {
			want = [6]byte{2, 0x12, 0x34, 0x56, 0xf8, 0xff}
		}
		check := func() {
			t.Helper()
			out := firmware(t, m, 0x754, func() []byte {
				in := sfRequest(function, 16)
				in[8] = 0x80
				return in
			}(), 272)
			if out[0] != 0 || !bytes.Equal(out[262:268], want[:]) {
				t.Fatalf("SF %d MAC: got %x (status %d), want %x", i, out[262:268], out[0], want)
			}
		}
		check()
		child.Reset()
		check()
		mustCommand(t, m, opDeallocSF, request)
		mustCommand(t, m, opAllocSF, request)
		check()
	}
}

func TestSFConfiguredMACSurvivesReset(t *testing.T) {
	m, _ := sfManager(t)
	mustCommand(t, m, opAllocSF, sfRequest(SFBaseID, 16))
	in := sfRequest(SFBaseID, 512)
	in[8], in[15] = 0x80, 8
	want := []byte{2, 9, 8, 7, 6, 5}
	copy(in[502:508], want)
	mustCommand(t, m, 0x755, in)
	child := m.sfs[0].model
	child.Reset()
	if !bytes.Equal(child.port.mac[:], want) {
		t.Fatalf("reset replaced configured MAC: %x", child.port.mac)
	}
}
