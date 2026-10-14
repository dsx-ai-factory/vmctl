// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"bytes"
	"encoding/binary"
	"os"
	"testing"
)

func fanoutRule(uid uint16, table, group uint32, targets []uint32) []byte {
	in := entryJump(uid, table, group, 0)
	in = append(in[:832], make([]byte, len(targets)*8)...)
	set(in, "set_fte_in", "ignore_flow_level", 1)
	set(in[64:], "flow_context", "destination_list_size", uint64(len(targets)))
	for i, id := range targets {
		binary.BigEndian.PutUint32(in[832+i*8:], 1<<24|id)
	}
	return in
}
func TestHWSFanoutCapturedRTCAndLifetime(t *testing.T) {
	m, mem, link, uid, pd, _, _, _, tir := ownedReceiveFixture(t)
	sq := uint32(1)
	uar := get32(m.objects[resourceKey{0x904, sq}].context[48:], "wq", "uar_page")
	rtc, stc := fdbTIRGraph(t, m, uid, pd, 0xa, tir)
	mustCommand(t, m, 0xa01, stcModify(uid, stc, 1, 0x86, 3, 0))
	source, group := ownedTable(t, m, uid, 4, 254)
	targets := make([]uint32, 16)
	for i := range targets {
		targets[i] = graphTable(t, m, uid, 254, true)
		mustCommand(t, m, 0x93c, rtcBind(uid, targets[i], rtc, 0))
	}
	in, err := os.ReadFile("testdata/mirror16-request-53.bin")
	if err != nil {
		t.Fatal(err)
	}
	if len(in) != 960 {
		t.Fatal("captured length")
	}
	binary.BigEndian.PutUint16(in[2:], uid)
	binary.BigEndian.PutUint32(in[20:], source)
	set(in[64:], "flow_context", "group_id", uint64(group))
	for i, id := range targets {
		binary.BigEndian.PutUint32(in[832+i*8:], 1<<24|id)
	}
	mustCommand(t, m, 0x936, in)
	userPostGTA(t, m, mem, uar, sq, gtaWQE(sq, rtc, 0, false, ethernetFrame()))
	m.fdbRoot = source
	if _, err := m.forwardSwitch(switchPacket{frame: ethernetFrame()}); err != nil {
		t.Fatal(err)
	}
	if len(link.tx) != 16 {
		t.Fatalf("replicas %d", len(link.tx))
	}
	for _, got := range link.tx {
		if !bytes.Equal(got, ethernetFrame()) {
			t.Fatal("changed replica")
		}
	}
	assertDestroyReference(t, m, 0x931, fanoutTableIn(uid, targets[15]))
	before := m.tables[source].entries[0]
	for _, bad := range []string{"duplicate", "foreign", "missing", "seventeen", "reserved", "mask", "self", "vport", "no_ignore"} {
		change := bytes.Clone(in)
		binary.BigEndian.PutUint16(change[6:], 1)
		change[27] = 4
		switch bad {
		case "self":
			binary.BigEndian.PutUint32(change[832:], 1<<24|source)
		case "vport":
			binary.BigEndian.PutUint32(change[832:], 0xffff)
		case "no_ignore":
			set(change, "set_fte_in", "ignore_flow_level", 0)
		case "duplicate":
			copy(change[840:848], change[832:840])
		case "foreign":
			other := steeringUID(t, m)
			foreign := graphTable(t, m, other, 254, true)
			binary.BigEndian.PutUint32(change[832:], 1<<24|foreign)
		case "missing":
			binary.BigEndian.PutUint32(change[832:], 1<<24|0xffffff)
		case "seventeen":
			change = append(change, change[832:840]...)
			set(change[64:], "flow_context", "destination_list_size", 17)
		case "reserved":
			change[836] = 1
		case "mask":
			change[27] = 0
			binary.BigEndian.PutUint32(change[832:], 1<<24|targets[1])
			binary.BigEndian.PutUint32(change[840:], 1<<24|targets[0])
		}
		ownerStatus(t, m, 0x936, change, 16, 3)
		if m.tables[source].entries[0] != before {
			t.Fatalf("%s published", bad)
		}
	}
	// Replacement releases only removed target pins; remaining RTC stays live.
	replacement := fanoutRule(uid, source, group, targets[:2])
	binary.BigEndian.PutUint16(replacement[6:], 1)
	replacement[27] = 4
	mustCommand(t, m, 0x936, replacement)
	mustCommand(t, m, 0x931, fanoutTableIn(uid, targets[15]))
	if _, err := m.forwardSwitch(switchPacket{frame: ethernetFrame()}); err != nil {
		t.Fatal(err)
	}
	if len(link.tx) != 18 {
		t.Fatal("replacement did not publish atomically")
	}
}

func fanoutTableIn(uid uint16, id uint32) []byte {
	in := steeringRequest(uid, 64)
	in[16] = 4
	binary.BigEndian.PutUint32(in[20:], id)
	return in
}

// These tests construct typed actions on firmware-created entries to isolate
// replication from the separately tested action encoders.
func fanoutWireTable(t *testing.T, m *Model, uid uint16) (uint32, *flowEntry) {
	t.Helper()
	id, g := ownedTable(t, m, uid, 4, 254)
	r := entryJump(uid, id, g, 0)
	binary.BigEndian.PutUint32(r[832:], 0xffff)
	mustCommand(t, m, 0x936, r)
	return id, m.tables[id].entries[0]
}

type fanoutSelectiveLink struct {
	testLink
	attempts int
}

func (l *fanoutSelectiveLink) TryTransmit(b []byte) bool {
	l.attempts++
	if l.attempts == 1 {
		return false
	}
	return l.testLink.TryTransmit(b)
}
func TestHWSFanoutAccountingIsolationAndCongestion(t *testing.T) {
	for _, blocked := range []bool{false, true} {
		t.Run(map[bool]string{false: "accepted", true: "first_full"}[blocked], func(t *testing.T) {
			m, _, link, uid, _, _, _, _, _, _ := userEntryFixture(t)
			source, g := ownedTable(t, m, uid, 4, 254)
			a, ea := fanoutWireTable(t, m, uid)
			b, eb := fanoutWireTable(t, m, uid)
			mustCommand(t, m, 0x936, fanoutRule(uid, source, g, []uint32{a, b}))
			prefix := m.tables[source].entries[0]
			counter := func() uint32 { return mustCommand(t, m, 0x939, resourceIn(uid, 0)) }
			prefix.counter = counter()
			ea.counter = counter()
			eb.counter = counter()
			ac, bc := ea.counter, eb.counter
			// Prefix makes the frame owned; both siblings must still get private copies.
			prefix.etherType = &etherTypeEdit{value: 0x1234}
			ea.etherType = &etherTypeEdit{value: 0x4321}
			prefix.metadata = &metadataSet{dst: 232, mask: 0xffffffff, value: 0xabcdef01}
			ea.metadata = &metadataSet{dst: 232, mask: 0xffffffff, value: 0x99887766}
			// A second table checks each branch's metadata without redoing ingress.
			for i, e := range []*flowEntry{ea, eb} {
				id, terminal := fanoutWireTable(t, m, uid)
				e.kind, e.destination = 1, id
				terminal.counter = e.counter
				e.counter = 0
				group := m.tables[id].groups[terminal.group]
				binary.BigEndian.PutUint32(group.mask[232:], 0xffffffff)
				group.words = significantWords(group.mask)
				value := uint32(0xabcdef01)
				if i == 0 {
					value = 0x99887766
				}
				binary.BigEndian.PutUint32(terminal.value[232:], value)
				// Shared state must consume two independent packet credits, not overwrite.
				e.meter = &meterAction{id: 99, register: 5, colorMask: 0xff}
			}
			meter := &meterObject{owner: uid}
			meter.data[0] = 0xa3
			meter.data[8] = 7
			meter.data[9] = 2
			m.meters[99] = meter
			m.fdbRoot = source
			selective := &fanoutSelectiveLink{}
			if blocked {
				m.link = selective
			}
			original := ethernetFrame()
			saved := bytes.Clone(original)
			if consumed, err := m.forwardSwitch(switchPacket{frame: original}); err != nil || !consumed {
				t.Fatalf("forward %v %v", consumed, err)
			}
			if !bytes.Equal(original, saved) {
				t.Fatal("mutated ingress frame")
			}
			got := link.tx
			if blocked {
				got = selective.tx
			}
			want := 2
			if blocked {
				want = 1
			}
			if len(got) != want {
				t.Fatalf("outputs %d", len(got))
			}
			if binary.BigEndian.Uint16(got[len(got)-1][12:]) != 0x1234 {
				t.Fatal("sibling inherited frame edit")
			}
			if !blocked && binary.BigEndian.Uint16(got[0][12:]) != 0x4321 {
				t.Fatal("first edit lost")
			}
			if m.flowCounters[prefix.counter].packets != 1 {
				t.Fatal("prefix counted per copy")
			}
			// The first full branch rolls back its meter debit; the accepted sibling
			// consumes one token. With both accepted, both tokens are consumed.
			tokens := float64(0)
			if blocked {
				tokens = 128
			}
			if meter.credit[0].tokens != tokens {
				t.Fatalf("shared meter tokens %v want%v", meter.credit[0].tokens, tokens)
			}
			firstCount := uint64(1)
			if blocked {
				firstCount = 0
			}
			if m.flowCounters[ac].packets != firstCount || m.flowCounters[bc].packets != 1 {
				t.Fatal("branch counters duplicated or committed on congestion")
			}
			if blocked && selective.attempts != 2 {
				t.Fatal("congestion replay or suppressed sibling")
			}
		})
	}
}
func TestHWSFanoutNestedBudgetAndPrefixOnce(t *testing.T) {
	m, _, link, uid, _, _, _, _, _, _ := userEntryFixture(t)
	source, g := ownedTable(t, m, uid, 4, 254)
	nested, ng := ownedTable(t, m, uid, 4, 254)
	a, _ := fanoutWireTable(t, m, uid)
	b, _ := fanoutWireTable(t, m, uid)
	mustCommand(t, m, 0x936, fanoutRule(uid, nested, ng, []uint32{a, b}))
	mustCommand(t, m, 0x936, fanoutRule(uid, source, g, []uint32{nested, a}))
	pc := mustCommand(t, m, 0x939, resourceIn(uid, 0))
	nc := mustCommand(t, m, 0x939, resourceIn(uid, 0))
	m.tables[source].entries[0].counter = pc
	m.tables[nested].entries[0].counter = nc
	m.fdbRoot = source
	if _, err := m.forwardSwitch(switchPacket{frame: ethernetFrame()}); err != nil {
		t.Fatal(err)
	}
	if len(link.tx) != 3 || m.flowCounters[pc].packets != 1 || m.flowCounters[nc].packets != 1 {
		t.Fatal("nested prefix duplicated")
	}
	// A legal same-level back edge plus fanout cycle cannot reset the budget.
	change := fanoutRule(uid, nested, ng, []uint32{source, b})
	binary.BigEndian.PutUint16(change[6:], 1)
	change[27] = 4
	mustCommand(t, m, 0x936, change)
	if _, err := m.forwardSwitch(switchPacket{frame: ethernetFrame()}); err != nil {
		t.Fatal(err)
	}
	if m.flowCounters[pc].packets > 65 || m.flowCounters[nc].packets > 64 || len(link.tx) > 67 {
		t.Fatal("unbounded replication")
	}
	// A non-forking cycle must also consume the shared traversal budget.
	ea := m.tables[a].entries[0]
	eb := m.tables[b].entries[0]
	ea.kind, ea.destination = 1, b
	eb.kind, eb.destination = 1, a
	change = fanoutRule(uid, source, g, []uint32{a, b})
	binary.BigEndian.PutUint16(change[6:], 1)
	change[27] = 4
	mustCommand(t, m, 0x936, change)
	before := len(link.tx)
	if _, err := m.forwardSwitch(switchPacket{frame: ethernetFrame()}); err != nil {
		t.Fatal(err)
	}
	if len(link.tx) != before {
		t.Fatal("cycle unexpectedly delivered")
	}
}

func TestHWSFanoutReceiveStateAndDirection(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(map[bool]string{false: "two_cqes", true: "second_cq_error"}[fail], func(t *testing.T) {
			m, mem, link, uid, pd, _, _, _, tir := ownedReceiveFixture(t)
			sq := uint32(1)
			uar := get32(m.objects[resourceKey{0x904, sq}].context[48:], "wq", "uar_page")
			txrtc, _ := fdbTIRGraph(t, m, uid, pd, 0xb, 0)
			source, g := ownedTable(t, m, uid, 4, 254)
			targets := make([]uint32, 2)
			for i := 0; i < 2; i++ {
				rtc, stc := fdbTIRGraph(t, m, uid, pd, 0xa, tir)
				tagSTC(t, m, uid, stc)
				if i == 0 {
					st := stcModify(uid, stc, 3, 5, 6, 0)
					copy(st[48:], []byte{0x30, 0x52, 0, 0, 0, 0x50, 0, 0})
					mustCommand(t, m, 0xa01, st)
				}
				targets[i] = graphTable(t, m, uid, 254, true)
				mustCommand(t, m, 0x93c, rtcBind(uid, targets[i], rtc, txrtc))
				w := tagWQE(sq, rtc, uint16(i*2), uint32(0x100+i), i == 0)
				userPostGTA(t, m, mem, uar, sq, w)
			}
			userPostGTA(t, m, mem, uar, sq, gtaWQE(sq, txrtc, 4, false, ethernetFrame()))
			mustCommand(t, m, 0x936, fanoutRule(uid, source, g, targets))
			m.fdbRoot = source
			// Two posted receives, enough CQ room after the three programming CQEs.
			copy(mem.data[0x52010:0x52020], mem.data[0x52000:0x52010])
			binary.BigEndian.PutUint32(mem.data[0x32000:], 2)
			binary.BigEndian.PutUint32(mem.data[0x30000:], m.cqs[1].producer)
			before := m.cqs[1].producer
			if fail { // First branch completes; the second CQ publication faults.
				mem.failWrite = uint64(0x40000 + ((before+1)&3)*64)
			}
			var meta [32]byte
			binary.BigEndian.PutUint32(meta[24:], 0xfedcba98)
			binary.BigEndian.PutUint32(meta[28:], 0xaabbccdd)
			consumed, err := m.forwardSwitch(switchPacket{source: 0xffff, frame: ethernetFrame(), metadata: &meta, registerB: 0x87654321, flowTag: 0x654321})
			if !consumed || (err != nil) != fail {
				t.Fatalf("consumed=%v err=%v", consumed, err)
			}
			want := uint32(2)
			if fail {
				want = 1
			}
			if m.cqs[1].producer != before+want || len(link.tx) != 0 {
				t.Fatal("RX branch direction/delivery")
			}
			for i := uint32(0); i < want; i++ {
				cqe := mem.data[0x40000+int((before+i)&3)*64:][:64]
				b := uint32(0x87654321)
				if i == 0 {
					b = 0xfedcba98
				}
				if binary.BigEndian.Uint32(cqe[36:]) != b || binary.BigEndian.Uint32(cqe[56:])&0xffffff != 0x100+i {
					t.Fatalf("branch%d B/tag leaked %x", i, cqe)
				}
			}
			if fail {
				return
			}
			// Firmware replicas enter RX even for host-origin packets. Post two
			// more receives; ordinary TX selection is covered separately.
			copy(mem.data[0x52020:0x52030], mem.data[0x52000:0x52010])
			copy(mem.data[0x52030:0x52040], mem.data[0x52000:0x52010])
			binary.BigEndian.PutUint32(mem.data[0x32000:], 4)
			binary.BigEndian.PutUint32(mem.data[0x30000:], m.cqs[1].producer)
			if _, err := m.forwardSwitch(switchPacket{source: 0, frame: ethernetFrame(), metadata: &meta}); err != nil {
				t.Fatal(err)
			}
			if len(link.tx) != 0 || m.cqs[1].producer != before+4 {
				t.Fatal("firmware replicas did not enter RX")
			}
		})
	}
}
func TestHWSFanoutCapabilityAndReservedContract(t *testing.T) {
	m, _ := sfManager(t)
	for _, current := range []uint16{0, 1} {
		for _, group := range []uint16{7, 8} {
			in := make([]byte, 16)
			binary.BigEndian.PutUint16(in[6:], group<<1|current)
			out := ownerStatus(t, m, 0x100, in, 4112, 0)
			want := uint64(0)
			if group == 8 {
				want = 4
			}
			if get(out[80:144], "flow_table_prop_layout", "log_max_destination") != want {
				t.Fatal("wrong destination cap")
			}
			if group == 7 && get(out[272:336], "flow_table_prop_layout", "log_max_destination") != 0 {
				t.Fatal("NIC_TX cap broadened")
			}
		}
	}
	m.switchID = 0
	in := make([]byte, 16)
	binary.BigEndian.PutUint16(in[6:], 17)
	out := firmware(t, m, 0x100, in, 4112)
	if out[0] == 0 && get(out[80:144], "flow_table_prop_layout", "log_max_destination") != 0 {
		t.Fatal("nonmanager cap")
	}
	for _, count := range []int{1, 2, 16, 17} {
		in := fanoutRule(1, 1, 1, make([]uint32, count))
		valid := validFirmwareFlowCommand(0x936, in)
		if valid != (count >= 2 && count <= 16) {
			t.Fatalf("count%d validator", count)
		}
		for _, at := range []int{24, 25, 26, 28, 31, 36, 63} {
			bad := bytes.Clone(in)
			bad[at] |= 1
			if validFirmwareFlowCommand(0x936, bad) {
				t.Fatalf("reserved%d", at)
			}
		}
	}
}

func TestHWSFanoutSharedVisitBudget(t *testing.T) {
	m, _, link, uid, _, _, _, _, _, _ := userEntryFixture(t)
	source, g := ownedTable(t, m, uid, 4, 254)
	targets := make([]uint32, 5)
	counters := make([]uint32, 5)
	for i := range targets {
		id, entry := fanoutWireTable(t, m, uid)
		targets[i] = id
		counters[i] = mustCommand(t, m, 0x939, resourceIn(uid, 0))
		entry.counter = counters[i]
		// Deliberately cyclic typed fixture exercises runtime guard independent of
		// command-level graph validation. Each branch otherwise gets64 visits.
		entry.kind, entry.destination = 1, id
	}
	mustCommand(t, m, 0x936, fanoutRule(uid, source, g, targets))
	m.fdbRoot = source
	if _, err := m.forwardSwitch(switchPacket{frame: ethernetFrame()}); err != nil {
		t.Fatal(err)
	}
	var total uint64
	for i, id := range counters {
		n := m.flowCounters[id].packets
		total += n
		if i < 4 && n != 64 || i == 4 && n != 0 {
			t.Fatalf("branch%d visits%d", i, n)
		}
	}
	if total != 256 || len(link.tx) != 0 {
		t.Fatal("replica visit budget reset or forwarded loop")
	}
}
