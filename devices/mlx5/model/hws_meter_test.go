// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"bytes"
	"encoding/binary"
	"testing"
	"time"
)

func ownedMeterWQE(sq, id uint32, index uint16) []byte {
	w := meterWQE(id)
	binary.BigEndian.PutUint32(w[4:], sq<<8|8)
	binary.BigEndian.PutUint16(w[1:], index)
	binary.BigEndian.PutUint64(w[56:], ^uint64(0))
	clear(w[64:])
	for _, at := range []int{64, 96} {
		w[at], w[at+8], w[at+9], w[at+10] = 0xa3, 7, 1, 20
	}
	return w
}

type hwsMeterFixture struct {
	m                        *Model
	mem                      *memory
	link                     *testLink
	uid                      uint16
	uar, sq, rtc, sid, meter uint32
	index                    uint16
	packet                   switchPacket
}

func newHWSMeterFixture(t *testing.T, pair byte) *hwsMeterFixture {
	t.Helper()
	m, mem, link, uid, uar, sq, rtc, target, root, group := userEntryFixture(t)
	pd := get32(m.objects[resourceKey{0x904, sq}].context[48:], "wq", "pd")
	id := mustCommand(t, m, 0xa00, ownedMeterRequest(uid, pd, 1))
	userPostGTA(t, m, mem, uar, sq, ownedMeterWQE(sq, id+1, 0))
	sid := binary.BigEndian.Uint32(m.hwsLeaves[resourceKey{hwsRTC, rtc}].context[32:])
	st := stcModify(uid, sid, 5, 0x12, 6, id)
	st[52] = 0x52
	mustCommand(t, m, 0xa01, st)
	next := graphTable(t, m, uid, 2, false)
	grp := steeringRequest(uid, 1024)
	grp[16] = 4
	binary.BigEndian.PutUint32(grp[20:], next)
	grp[63] = 8
	binary.BigEndian.PutUint32(grp[64+216:], 0xffffffff)
	gid := mustCommand(t, m, 0x933, grp)
	in := steeringRequest(uid, 840)
	in[16] = 4
	binary.BigEndian.PutUint32(in[20:], next)
	ctx := in[64:]
	set(ctx, "flow_context", "group_id", uint64(gid))
	set(ctx, "flow_context", "action", 4)
	set(ctx, "flow_context", "destination_list_size", 1)
	binary.BigEndian.PutUint32(section(ctx, "flow_context", "match_value")[216:], 0xa5a5a502)
	binary.BigEndian.PutUint32(ctx[768:], 0xffff)
	mustCommand(t, m, 0x936, in)
	mustCommand(t, m, 0xa01, stcModify(uid, sid, 6, 0x82, 3, next))
	w := gtaWQE(sq, rtc, 2, false, ethernetFrame())
	binary.BigEndian.PutUint32(w[20:], 3<<29)
	binary.BigEndian.PutUint32(w[24:], 6)
	binary.BigEndian.PutUint32(w[32:], 5)
	clear(w[36:40])
	binary.BigEndian.PutUint32(w[88:], 1)
	binary.BigEndian.PutUint32(w[92:], 4|uint32(pair))
	userPostGTA(t, m, mem, uar, sq, w)
	mustCommand(t, m, 0x936, entryJump(0, root, group, target))
	metadata := new([32]byte)
	binary.BigEndian.PutUint32(metadata[8:], 0xa5a5a5fc)
	return &hwsMeterFixture{m: m, mem: mem, link: link, uid: uid, uar: uar, sq: sq, rtc: rtc, sid: sid, meter: id, index: 4, packet: switchPacket{source: 0, frame: ethernetFrame(), metadata: metadata}}
}
func (f *hwsMeterFixture) post(t *testing.T, w []byte) {
	t.Helper()
	binary.BigEndian.PutUint32(f.mem.data[0x30000:], f.m.cqs[1].producer)
	binary.BigEndian.PutUint16(w[1:], f.index)
	userPostGTA(t, f.m, f.mem, f.uar, f.sq, w)
	f.index += 2
}
func (f *hwsMeterFixture) forward(t *testing.T) {
	t.Helper()
	if _, err := f.m.forwardSwitch(f.packet); err != nil {
		t.Fatal(err)
	}
}
func TestHWSMeterQueuedStateColorAndLifetime(t *testing.T) {
	for _, pair := range []byte{0, 1} {
		f := newHWSMeterFixture(t, pair)
		object := f.m.meters[f.meter+1]
		f.forward(t)
		f.forward(t)
		if len(f.link.tx) != 1 || !bytes.Equal(f.link.tx[0], f.packet.frame) || object.credit[pair].tokens != 0 || !object.credit[1-pair].updated.IsZero() || !f.m.meters[f.meter].credit[0].updated.IsZero() {
			t.Fatal("meter green/red/range/pair isolation")
		}
		ownerStatus(t, f.m, 0xa03, hwsRequest(f.uid, meterObjectType, f.meter, 16), 16, 6)
		ownerStatus(t, f.m, 0xa01, stcModify(f.uid, f.sid, 5, 0, 6, 0), 16, 6)
		// Real ASO reprogramming resets only the selected object's selected meter.
		w := ownedMeterWQE(f.sq, f.meter+1, 0)
		if pair == 0 {
			binary.BigEndian.PutUint64(w[56:], 0xffffffff00000000)
		} else {
			binary.BigEndian.PutUint64(w[56:], 0xffffffff)
		}
		f.post(t, w)
		f.forward(t)
		if len(f.link.tx) != 2 {
			t.Fatal("queued meter reset did not replenish burst")
		}
		f.post(t, gtaWQE(f.sq, f.rtc, 0, true, f.packet.frame))
		f.forward(t)
		if len(f.link.tx) != 2 {
			t.Fatal("deleted ASO entry active")
		}
		mustCommand(t, f.m, 0xa01, stcModify(f.uid, f.sid, 5, 0, 6, 0))
		mustCommand(t, f.m, 0xa03, hwsRequest(f.uid, meterObjectType, f.meter, 16))
	}
}
func TestHWSMeterBackpressureAndRefill(t *testing.T) {
	f := newHWSMeterFixture(t, 0)
	object := f.m.meters[f.meter+1]
	f.link.blocked = true
	for i := 0; i < 3; i++ {
		f.forward(t)
	}
	if !object.credit[0].updated.IsZero() {
		t.Fatal("queue-full drop consumed credits")
	}
	f.link.blocked = false
	f.forward(t)
	f.forward(t)
	if len(f.link.tx) != 1 {
		t.Fatal("backpressure changed burst")
	}
	w := ownedMeterWQE(f.sq, f.meter+1, 0)
	w[75] = 1
	f.post(t, w)
	match := switchMatch(f.packet)
	now := time.Unix(100, 0)
	for i, dt := range []time.Duration{0, 0, time.Second} {
		hit, out, e, lookupErr := f.m.evaluateFlow(f.m.fdbRoot, match, f.packet.frame, now.Add(dt))
		if lookupErr != nil {
			t.Fatal(lookupErr)
		}
		green := hit != nil
		if green != (i != 1) || binary.BigEndian.Uint32(out[216:220]) != 0xa5a5a500+uint32(map[bool]int{true: 2, false: 0}[green]) {
			t.Fatal("stateful meter/refill/C5")
		}
		e.commit()
	}
}
func TestHWSMeterProgrammingProtectionAndCQAtomicity(t *testing.T) {
	m, mem, uid, uar, _, sq, _ := devxQueueFixture(t)
	pd := get32(m.objects[resourceKey{0x904, sq}].context[48:], "wq", "pd")
	id := mustCommand(t, m, 0xa00, ownedMeterRequest(uid, pd, 0))
	w := ownedMeterWQE(sq, id, 0)
	copy(mem.data[0x50000:], w)
	binary.BigEndian.PutUint32(mem.data[0x31004:], 2)
	mem.failWrite = 0x4003f
	var db [8]byte
	binary.BigEndian.PutUint32(db[4:], sq<<8|1)
	if err := m.Write(uint64(uar)<<12|0x800, binary.LittleEndian.Uint64(db[:]), 8); err != nil {
		t.Fatal(err)
	}
	if err := m.HandleEvents(); err == nil {
		t.Fatal("CQ fault hidden")
	}
	if !allZero(m.meters[id].data[:]) || m.cqs[1].producer != 0 {
		t.Fatal("unpublished ASO changed meter")
	}
	mem.failWrite = ^uint64(0)
	resetGTAQueue(t, m, sq)
	ringOwnedSQ(t, m, uar, sq)
	if m.meters[id].data[0] != 0xa3 || m.cqs[1].producer != 1 {
		t.Fatal("ASO retry failed")
	}
	for _, bad := range []string{"uid", "pd", "byte_mode", "red_start", "color_aware", "two_bucket", "operand", "reserved"} {
		t.Run(bad, func(t *testing.T) {
			m, mem, uid, uar, _, sq, _ := devxQueueFixture(t)
			pd := get32(m.objects[resourceKey{0x904, sq}].context[48:], "wq", "pd")
			id := mustCommand(t, m, 0xa00, ownedMeterRequest(uid, pd, 0))
			w := ownedMeterWQE(sq, id, 0)
			switch bad {
			case "uid":
				m.meters[id].owner++
			case "pd":
				m.meters[id].pd++
			case "byte_mode":
				w[64] = 0xa0
			case "red_start":
				w[64] = 0x83
			case "color_aware":
				w[64] = 0xb3
			case "two_bucket":
				w[80] = 1
			case "operand":
				w[29] = 0
			case "reserved":
				w[16] = 1
			}
			userPostGTA(t, m, mem, uar, sq, w)
			if !allZero(m.meters[id].data[:]) || mem.data[0x4003f] != 0xd0 {
				t.Fatal("invalid meter programming succeeded")
			}
		})
	}
}

func TestHWSMeterSTCAndGTAIsolation(t *testing.T) {
	f := newHWSMeterFixture(t, 0)
	other := steeringUID(t, f.m)
	pd := mustCommand(t, f.m, 0x800, steeringRequest(other, 16))
	foreign := mustCommand(t, f.m, 0xa00, ownedMeterRequest(other, pd, 0))
	st := stcModify(f.uid, f.sid, 7, 0x12, 6, foreign)
	st[52] = 0x52
	ownerStatus(t, f.m, 0xa01, st, 16, 3)
	for _, dir := range []byte{0, 1} {
		in := hwsRequest(f.uid, hwsSTC, 0, 144)
		in[33] = dir
		id := mustCommand(t, f.m, 0xa00, in)
		st := stcModify(f.uid, id, 0, 0x12, 6, f.meter)
		st[52] = 0x52
		ownerStatus(t, f.m, 0xa01, st, 16, 2)
	}
	for _, at := range []int{34, 52, 53, 63} {
		st := stcModify(f.uid, f.sid, 7, 0x12, 6, f.meter)
		st[52] = 0x52
		st[at] ^= 1
		ownerStatus(t, f.m, 0xa01, st, 16, 3)
	}
	for _, bad := range []string{"range", "overflow", "color_reserved", "yellow", "undefined", "combo", "reserved", "extra_edit"} {
		t.Run(bad, func(t *testing.T) {
			f := newHWSMeterFixture(t, 0)
			w := gtaWQE(f.sq, f.rtc, 4, false, f.packet.frame)
			binary.BigEndian.PutUint32(w[20:], 3<<29)
			binary.BigEndian.PutUint32(w[24:], 6)
			binary.BigEndian.PutUint32(w[32:], 5)
			clear(w[36:40])
			binary.BigEndian.PutUint32(w[88:], 1)
			binary.BigEndian.PutUint32(w[92:], 4)
			switch bad {
			case "range":
				binary.BigEndian.PutUint32(w[88:], 2)
			case "overflow":
				binary.BigEndian.PutUint32(w[88:], 0xffffffff)
			case "color_reserved":
				binary.BigEndian.PutUint32(w[92:], 8)
			case "yellow":
				binary.BigEndian.PutUint32(w[92:], 2)
			case "undefined":
				binary.BigEndian.PutUint32(w[92:], 6)
			case "combo":
				binary.BigEndian.PutUint32(w[20:], 4<<29)
			case "reserved":
				w[84] = 1
			case "extra_edit":
				st := stcModify(f.uid, f.sid, 7, 6, 6, 0)
				binary.BigEndian.PutUint16(st[48:], 0x1053)
				mustCommand(t, f.m, 0xa01, st)
				binary.BigEndian.PutUint32(w[36:], 7)
			}
			f.post(t, w)
			if f.mem.data[0x400bf] != 0xd0 {
				t.Fatal("invalid ASO rule lacks error CQE")
			}
			f.forward(t)
			if len(f.link.tx) != 1 {
				t.Fatal("invalid replacement removed original rule")
			}
		})
	}
}
func TestHWSMeterPDReferenceAndReset(t *testing.T) {
	m, mem, _, uid, uar, sq, rtc, _, _, _ := userEntryFixture(t)
	pd := mustCommand(t, m, 0x800, steeringRequest(uid, 16))
	id := mustCommand(t, m, 0xa00, ownedMeterRequest(uid, pd, 0))
	sid := binary.BigEndian.Uint32(m.hwsLeaves[resourceKey{hwsRTC, rtc}].context[32:])
	st := stcModify(uid, sid, 5, 0x12, 6, id)
	st[52] = 0x52
	mustCommand(t, m, 0xa01, st)
	w := gtaWQE(sq, rtc, 0, false, ethernetFrame())
	binary.BigEndian.PutUint32(w[20:], 3<<29)
	binary.BigEndian.PutUint32(w[32:], 5)
	clear(w[36:40])
	binary.BigEndian.PutUint32(w[92:], 4)
	userPostGTA(t, m, mem, uar, sq, w)
	if mem.data[0x4003f] != 0xd0 {
		t.Fatal("foreign-PD meter rule accepted")
	}
	assertDestroyReference(t, m, 0xa03, hwsRequest(uid, meterObjectType, id, 16))
	mustCommand(t, m, 0xa01, stcModify(uid, sid, 5, 0, 6, 0))
	mustCommand(t, m, 0xa03, hwsRequest(uid, meterObjectType, id, 16))
	ownerStatus(t, m, 0xa01, st, 16, 3)
	m.resetResources()
	if len(m.meters) != 0 || len(m.hwsLeaves) != 0 {
		t.Fatal("meter reset leaked graph")
	}
}
func TestHWSMeterCapabilityContract(t *testing.T) {
	m, _ := sfManager(t)
	for _, modifier := range []uint16{0x18, 0x19} {
		in := make([]byte, 16)
		binary.BigEndian.PutUint16(in[6:], modifier)
		out := firmware(t, m, 0x100, in, 4112)
		if out[0] != 0 || out[19] != 0x20 {
			t.Fatal("C5 return capability differs from real supported register")
		}
	}
	in := make([]byte, 16)
	binary.BigEndian.PutUint16(in[6:], 0x41)
	out := firmware(t, m, 0x100, in, 4112)
	if out[0] != 0 || !allZero(out[0x90:0x94]) {
		t.Fatal("invented general2 ASO return extension")
	}
}
