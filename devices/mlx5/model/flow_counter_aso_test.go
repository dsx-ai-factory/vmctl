// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"encoding/binary"
	"testing"
)

func counterPDRequest(uid uint16, pd uint32, log byte) []byte {
	in := steeringRequest(uid, 16)
	binary.BigEndian.PutUint32(in[8:], pd)
	in[14] = log
	return in
}
func TestFlowCounterPDAllocation(t *testing.T) {
	m, _ := sfManager(t)
	uid, other := steeringUID(t, m), steeringUID(t, m)
	pd := mustCommand(t, m, 0x800, steeringRequest(uid, 16))
	in := counterPDRequest(uid, pd, 2)
	id := mustCommand(t, m, 0x939, in)
	if id%4 != 0 || len(m.flowCounters) != 4 || m.flowCounters[id+3].pd != pd {
		t.Fatal("PD counter range")
	}
	ownerStatus(t, m, 0x939, counterPDRequest(other, pd, 2), 16, 3)
	ownerStatus(t, m, 0x939, counterPDRequest(uid, 0xffffff, 2), 16, 3)
	ownerStatus(t, m, 0x939, counterPDRequest(uid, pd, flowCounterMaxLog+1), 16, 3)
	in[15] = 1
	ownerStatus(t, m, 0x939, in, 16, 3)
	d := steeringRequest(uid, 16)
	binary.BigEndian.PutUint32(d[8:], pd)
	ownerStatus(t, m, 0x801, d, 16, 6)
	binary.BigEndian.PutUint32(d[8:], id)
	mustCommand(t, m, 0x93a, d)
	binary.BigEndian.PutUint32(d[8:], pd)
	mustCommand(t, m, 0x801, d)
	if len(m.flowCounters) != 0 {
		t.Fatal("counter leak")
	}
}

func counterASOFixture(t *testing.T) (*Model, *memory, uint16, uint32, uint32, uint32, uint32, uint32) {
	m, mem, uid, uar, _, sq, _ := devxQueueFixture(t)
	pd := get32(m.objects[resourceKey{0x904, sq}].context[48:], "wq", "pd")
	u := steeringRequest(uid, 64)
	binary.BigEndian.PutUint64(u[40:], 2)
	binary.BigEndian.PutUint64(u[48:], 0x60003)
	binary.BigEndian.PutUint64(u[56:], 0x64003)
	mid := mustCommand(t, m, 0xa08, u)
	kid := mustCommand(t, m, 0x200, registeredKeyInput(uid, pd, mid))
	id := mustCommand(t, m, 0x939, counterPDRequest(uid, pd, 2))
	return m, mem, uid, uar, sq, kid<<8 | 0x77, id, mid
}
func counterASOWQE(sq, id, key uint32, index uint16) []byte {
	w := gtaWQE(sq, id/4, index, false, ethernetFrame())
	w[0], w[3] = flowCounterASOOpmod, 0x2d
	clear(w[16:])
	binary.BigEndian.PutUint64(w[16:], 0x100000ffa|1)
	binary.BigEndian.PutUint32(w[24:], key)
	binary.BigEndian.PutUint32(w[28:], 0x40000040)
	binary.BigEndian.PutUint64(w[56:], ^uint64(0))
	return w
}
func TestFlowCounterASOQueuedRead(t *testing.T) {
	m, mem, _, uar, sq, key, id, _ := counterASOFixture(t)
	for n := uint32(0); n < 4; n++ {
		m.flowCounters[id+n].packets = uint64(101 + n)
		m.flowCounters[id+n].octets = uint64(1001 + n)
	}
	userPostGTA(t, m, mem, uar, sq, counterASOWQE(sq, id, key, 0))
	got := append(append([]byte{}, mem.data[0x60ffa:0x61000]...), mem.data[0x64000:0x6403a]...)
	for n := uint32(0); n < 4; n++ {
		if binary.BigEndian.Uint64(got[n*16:]) != uint64(101+n) || binary.BigEndian.Uint64(got[n*16+8:]) != uint64(1001+n) || m.flowCounters[id+n].packets != uint64(101+n) {
			t.Fatalf("counter%d result %x", n, got)
		}
	}
	if m.cqs[1].producer != 1 || mem.data[0x4003f] != 0 {
		t.Fatal("missing ASO CQE")
	}
	m.flowCounters[id].packets = 999
	vendor := counterASOWQE(sq, id, key, 2)
	clear(vendor[56:64]) // Actual nv_hws counter engine mask.
	userPostGTA(t, m, mem, uar, sq, vendor)
	got = append(append([]byte{}, mem.data[0x60ffa:0x61000]...), mem.data[0x64000:0x6403a]...)
	if binary.BigEndian.Uint64(got) != 999 {
		t.Fatal("wrapped second read stale")
	}
}
func TestFlowCounterASOProtection(t *testing.T) {
	for _, bad := range []string{"foreign_counter", "foreign_pd", "foreign_key", "pa_key", "stale", "overflow", "permission", "operand", "opmod"} {
		t.Run(bad, func(t *testing.T) {
			m, mem, uid, uar, sq, key, id, mid := counterASOFixture(t)
			m.flowCounters[id].packets = 99
			w := counterASOWQE(sq, id, key, 0)
			switch bad {
			case "foreign_counter":
				m.flowCounters[id+3].owner = uid + 1
			case "foreign_pd":
				m.flowCounters[id].pd++
			case "foreign_key":
				m.registeredKeys[key>>8].owner = uid + 1
			case "pa_key":
				delete(m.registeredKeys, key>>8)
			case "stale":
				delete(m.flowCounters, id)
				delete(m.flowCounters, id+1)
				delete(m.flowCounters, id+2)
				delete(m.flowCounters, id+3)
			case "overflow":
				binary.BigEndian.PutUint64(w[16:], ^uint64(0))
			case "permission":
				m.userMemory[mid].pages[1] &^= 2
			case "operand":
				w[29] = 0x11
			case "opmod":
				w[0] = 0x7f
			}
			userPostGTA(t, m, mem, uar, sq, w)
			if !allZero(mem.data[0x60ffa:0x61000]) || !allZero(mem.data[0x64000:0x6403a]) {
				t.Fatal("invalid read wrote memory")
			}
			if mem.data[0x4003f] != 0xd0 {
				t.Fatal("missing error CQE")
			}
		})
	}
}
func TestFlowCounterASOFailureRecovery(t *testing.T) {
	for _, address := range []uint64{0x64000, 0x4003f} {
		t.Run(string(rune(address)), func(t *testing.T) {
			m, mem, _, uar, sq, key, id, _ := counterASOFixture(t)
			m.flowCounters[id].packets = 77
			copy(mem.data[0x50000:], counterASOWQE(sq, id, key, 0))
			binary.BigEndian.PutUint32(mem.data[0x31004:], 2)
			mem.failWrite = address
			var db [8]byte
			binary.BigEndian.PutUint32(db[4:], sq<<8|1)
			if err := m.Write(uint64(uar)<<12|0x800, binary.LittleEndian.Uint64(db[:]), 8); err != nil {
				t.Fatal(err)
			}
			if err := m.HandleEvents(); err == nil {
				t.Fatal("DMA failure hidden")
			}
			if m.cqs[1].producer != 0 || m.objects[resourceKey{0x904, sq}].consumer != 0 || m.flowCounters[id].packets != 77 {
				t.Fatal("failed read committed or changed counter")
			}
			mem.failWrite = ^uint64(0)
			resetGTAQueue(t, m, sq)
			ringOwnedSQ(t, m, uar, sq)
			if m.cqs[1].producer != 1 || m.flowCounters[id].packets != 77 {
				t.Fatal("retry did not complete")
			}
		})
	}
}
func TestFlowCounterASOCapability(t *testing.T) {
	m, _ := sfManager(t)
	out := firmware(t, m, 0x100, make([]byte, 16), 4112)
	if out[0] != 0 || get(out[16:], "cmd_hca_cap", "alloc_flow_counter_pd") != 1 || get(out[16:], "cmd_hca_cap", "flow_counter_access_aso") != 1 || get(out[16:], "cmd_hca_cap", "flow_access_aso_opc_mod") != uint64(flowCounterASOOpmod) {
		t.Fatal("counter capability mismatch")
	}
}
func TestFlowCounterASOGroupReservation(t *testing.T) {
	m, _ := sfManager(t)
	uid, other := steeringUID(t, m), steeringUID(t, m)
	pd := mustCommand(t, m, 0x800, steeringRequest(uid, 16))
	pd2 := mustCommand(t, m, 0x800, steeringRequest(other, 16))
	id := mustCommand(t, m, 0x939, counterPDRequest(uid, pd, 0))
	next := mustCommand(t, m, 0x939, counterPDRequest(other, pd2, 1))
	if id%4 != 0 || next%4 != 0 || id/4 == next/4 {
		t.Fatal("foreign PDs share ASO group")
	}
	for n := 0; n < 8; n++ {
		legacy := mustCommand(t, m, 0x939, make([]byte, 16))
		if legacy/4 == id/4 || legacy/4 == next/4 {
			t.Fatal("legacy counter entered reserved ASO group")
		}
	}
	d := steeringRequest(uid, 16)
	binary.BigEndian.PutUint32(d[8:], id)
	mustCommand(t, m, 0x93a, d)
	if reused := mustCommand(t, m, 0x939, counterPDRequest(uid, pd, 0)); reused != id {
		t.Fatal("reserved group not released")
	}
}
