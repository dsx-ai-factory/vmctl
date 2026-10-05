// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"encoding/binary"
	"testing"
	"time"

	"github.com/nvidia-dev/vmctl/devices/mlx5/internal/statistics"
)

func createMeter(t *testing.T, m *Model, pd uint32, log byte) uint32 {
	t.Helper()
	in := make([]byte, 144)
	in[7] = meterObjectType
	in[12] = log
	binary.BigEndian.PutUint32(in[32:36], pd)
	return mustCommand(t, m, 0xa00, in)
}

func meterHeader(id uint32) []byte {
	in := make([]byte, 16)
	in[7] = meterObjectType
	binary.BigEndian.PutUint32(in[8:12], id)
	return in
}

func TestMeterObjectLifecycle(t *testing.T) {
	m, _, _ := packetFixture(t)
	id := createMeter(t, m, 1, 2)
	if id%4 != 0 {
		t.Fatalf("unaligned range: %d", id)
	}
	query := meterHeader(id)
	query[15] = 3
	out := firmware(t, m, 0xa02, query, 144)
	if out[0] != 0 || binary.BigEndian.Uint32(out[32:36]) != 1 {
		t.Fatalf("query: %x", out)
	}
	query[15] = 4
	if out := firmware(t, m, 0xa02, query, 144); out[0] != 3 {
		t.Fatalf("out-of-range query: %x", out[0])
	}
	if out := firmware(t, m, 0xa03, meterHeader(id+1), 16); out[0] != 5 {
		t.Fatalf("interior free: %x", out[0])
	}
	mustCommand(t, m, 0xa03, meterHeader(id))
	if len(m.meters) != 0 {
		t.Fatal("range leaked")
	}
	if out := firmware(t, m, 0xa02, meterHeader(id), 144); out[0] != 5 {
		t.Fatalf("query freed object: %x", out[0])
	}
	createMeter(t, m, 1, 0)
	m.Reset()
	if len(m.meters) != 0 {
		t.Fatal("reset leaked meters")
	}
}

func TestMeterProtectionDomainLifetime(t *testing.T) {
	m, _ := newTestModel(t)
	m.initialized = true
	pd := mustCommand(t, m, 0x800, make([]byte, 16))
	id := createMeter(t, m, pd, 0)
	in := make([]byte, 16)
	binary.BigEndian.PutUint32(in[8:12], pd)
	if out := firmware(t, m, 0x801, in, 16); out[0] != 6 {
		t.Fatalf("freed meter PD: %x", out[0])
	}
	mustCommand(t, m, 0xa03, meterHeader(id))
	mustCommand(t, m, 0x801, in)
}

func meterWQE(id uint32) []byte {
	w := make([]byte, 128)
	w[0], w[3], w[7], w[11] = 2, 0x2d, 8, 8
	w[6] = 1 // SQ 1
	binary.BigEndian.PutUint32(w[12:16], id)
	w[28], w[29], w[31] = 0x40, 0x11, 0x40
	binary.BigEndian.PutUint64(w[56:64], 0x80ffffff00000000)
	w[64], w[72], w[73], w[74], w[75] = 0xa3, 7, 2, 20, 1
	return w
}

func TestMeterASOCompletesWithoutCarrier(t *testing.T) {
	m, mem, link := packetFixture(t)
	m.port.admin = 0
	id := createMeter(t, m, 1, 0)
	wqe := meterWQE(id)
	copy(mem.data[0x50000:], wqe)
	binary.BigEndian.PutUint32(mem.data[0x30014:], 2)
	sq := m.objects[resourceKey{0x904, 1}]
	if ok, err := m.transmit(1, sq); err != nil || !ok {
		t.Fatalf("ASO: %v %v", ok, err)
	}
	if sq.consumer != 2 || m.cqs[1].producer != 1 || len(link.tx) != 0 {
		t.Fatalf("ASO did not complete independently of carrier: consumer=%d CQ=%d packets=%d", sq.consumer, m.cqs[1].producer, len(link.tx))
	}
	out := firmware(t, m, 0xa02, meterHeader(id), 144)
	if out[0] != 0 || !bytes.Equal(out[80:112], wqe[64:96]) || !allZero(out[112:144]) {
		t.Fatalf("meter update: %x", out)
	}
}

func TestMeterASORejectsInvalidUpdateAtomically(t *testing.T) {
	for _, tc := range []struct {
		name   string
		offset int
		value  byte
	}{
		{"wrong PD object", 15, 255}, {"read request", 23, 1}, {"condition", 29, 0x22}, {"reserved", 65, 1}, {"unsupported bucket", 64, 0xe3}, {"unsupported byte mode", 64, 0xa0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, _, _ := packetFixture(t)
			id := createMeter(t, m, 1, 0)
			w := meterWQE(id)
			binary.BigEndian.PutUint64(w[56:64], ^uint64(0))
			w[tc.offset] = tc.value
			if m.writeMeterASO(m.objects[resourceKey{0x904, 1}], w) {
				t.Fatal("invalid ASO succeeded")
			}
			if !allZero(m.meters[id].data[:]) {
				t.Fatal("invalid ASO changed meter")
			}
		})
	}
}

func TestMeterCreditBurstAndRefill(t *testing.T) {
	p := make([]byte, 32)
	p[8], p[9], p[10], p[11] = 7, 2, 20, 1
	now := time.Unix(100, 0)
	var credit meterCredit
	for i := 0; i < 3; i++ {
		next, green := credit.consume(p, 128, now)
		if green != (i < 2) {
			t.Fatalf("packet %d green=%v", i, green)
		}
		credit = next
	}
	next, green := credit.consume(p, 128, now.Add(time.Second))
	if !green || next.tokens != 128 {
		t.Fatalf("refill did not saturate: %+v green=%v", next, green)
	}
	next, green = next.consume(p, 128, now)
	if !green || next.updated != now.Add(time.Second) {
		t.Fatal("clock reversal created credit or moved timestamp backwards")
	}
}

func meterFlowFixture(t *testing.T) (*Model, *testLink, uint32, uint32, uint32) {
	t.Helper()
	m, _, link := packetFixture(t)
	m.sfSupported = true
	m.switchID = 1
	meter := createMeter(t, m, 1, 0)
	w := meterWQE(meter)
	w[73], w[75] = 1, 0 // exactly one packet, no refill
	if !m.writeMeterASO(m.objects[resourceKey{0x904, 1}], w) {
		t.Fatal("program meter")
	}
	counter := mustCommand(t, m, 0x939, make([]byte, 16))
	var tables, groups [3]uint32
	for i := range tables {
		in := make([]byte, 64)
		in[16] = 4
		set(in[24:], "flow_table_context", "level", uint64(i))
		tables[i] = mustCommand(t, m, 0x930, in)
		in = make([]byte, 1024)
		in[16] = 4
		binary.BigEndian.PutUint32(in[20:], tables[i])
		if i == 1 {
			in[63] = 8
			binary.BigEndian.PutUint32(in[64+216:], 3)
		}
		groups[i] = mustCommand(t, m, 0x933, in)
	}
	for i := range tables {
		in := make([]byte, 840)
		in[16] = 4
		binary.BigEndian.PutUint32(in[20:], tables[i])
		ctx := in[64:]
		set(ctx, "flow_context", "group_id", uint64(groups[i]))
		if i == 1 {
			set(ctx, "flow_context", "action", 10)
			set(ctx, "flow_context", "flow_counter_list_size", 1)
			binary.BigEndian.PutUint32(ctx[768:], counter)
		} else {
			set(ctx, "flow_context", "action", 4)
			set(ctx, "flow_context", "destination_list_size", 1)
			binary.BigEndian.PutUint32(ctx[768:], 0xffff)
			if i == 0 {
				set(ctx, "flow_context", "action", 0x4004)
				binary.BigEndian.PutUint32(ctx[576:], 0x80000000|meter)
				binary.BigEndian.PutUint32(ctx[580:], 0x52000004)
				binary.BigEndian.PutUint32(ctx[768:], 0x01000000|tables[1])
			}
		}
		mustCommand(t, m, 0x936, in)
	}
	in := make([]byte, 64)
	in[16] = 4
	binary.BigEndian.PutUint32(in[20:], tables[1])
	set(in[24:], "flow_table_context", "table_miss_action", 1)
	set(in[24:], "flow_table_context", "table_miss_id", uint64(tables[2]))
	mustCommand(t, m, 0x93c, in)
	m.fdbRoot = tables[0]
	m.port.admin, m.port.vportAdmin = 1, 2
	return m, link, meter, counter, tables[0]
}

func TestMeterFlowColorDropAndCounters(t *testing.T) {
	m, link, meter, counter, table := meterFlowFixture(t)
	packet := switchPacket{source: 0, sqn: 1, frame: ethernetFrame()}
	for range 3 {
		if ok, err := m.forwardSwitch(packet); err != nil || !ok {
			t.Fatalf("forward: %v %v", ok, err)
		}
	}
	if len(link.tx) != 1 {
		t.Fatalf("meter passed %d packets, want 1", len(link.tx))
	}
	query := make([]byte, 32)
	binary.BigEndian.PutUint32(query[28:], counter)
	query[24] = 0x80
	out := firmware(t, m, 0x93b, query, 32)
	if out[0] != 0 || binary.BigEndian.Uint64(out[16:24]) != 2 || binary.BigEndian.Uint64(out[24:32]) != 120 {
		t.Fatalf("drop counter: %x", out)
	}
	out = firmware(t, m, 0x93b, query, 32)
	if !allZero(out[16:]) {
		t.Fatal("clear did not clear counter")
	}
	if out := firmware(t, m, 0xa03, meterHeader(meter), 16); out[0] != 6 {
		t.Fatal("destroyed referenced meter")
	}
	in := make([]byte, 64)
	in[16] = 4
	binary.BigEndian.PutUint32(in[20:], table)
	mustCommand(t, m, 0x938, in)
	mustCommand(t, m, 0xa03, meterHeader(meter))
}

func TestMeterBackpressureAndInspectionDoNotConsumeCredit(t *testing.T) {
	m, link, meter, counter, _ := meterFlowFixture(t)
	packet := switchPacket{source: 0, sqn: 1, frame: ethernetFrame()}
	c := &statistics.Collection{}
	m.SetStatistics(c)
	link.blocked = true
	for range 3 {
		if _, err := m.lookupFlow(m.fdbRoot, switchMatch(packet)); err != nil {
			t.Fatal(err)
		}
		if ok, err := m.forwardSwitch(packet); err != nil || !ok {
			t.Fatalf("blocked forward: consumed=%v error=%v", ok, err)
		}
	}
	if !m.meters[meter].credit[0].updated.IsZero() || m.flowCounters[counter].packets != 0 {
		t.Fatal("speculative lookup or dropped backpressure changed meter or counters")
	}
	if got := c.Snapshot()["pf"]["queue_full_drops"]; got != 3 {
		t.Fatalf("blocked forwards were not dropped and counted: queue_full_drops=%d", got)
	}
	link.blocked = false
	for range 2 {
		if ok, err := m.forwardSwitch(packet); err != nil || !ok {
			t.Fatalf("forward: %v %v", ok, err)
		}
	}
	if len(link.tx) != 1 || m.flowCounters[counter].packets != 1 {
		t.Fatal("retry changed burst allowance")
	}
}

func TestMeterCapabilities(t *testing.T) {
	m, _ := sfManager(t)
	caps := m.maximumCaps()
	if get(caps[:], "cmd_hca_cap", "general_obj_types")&(1<<meterObjectType) == 0 || get(caps[:], "cmd_hca_cap", "qos") != 1 {
		t.Fatal("meter capabilities absent")
	}
	in := make([]byte, 16)
	in[7] = 25
	out := firmware(t, m, 0x100, in, 4112)
	if out[0] != 0 || out[16+36] != 0 || out[16+37] != 13 || out[16+38] != 13 {
		t.Fatalf("meter allocation limits: %x", out[:56])
	}
	in[7] = 17
	out = firmware(t, m, 0x100, in, 4112)
	properties := out[80:144]
	for _, name := range []string{"execute_aso", "flow_counter", "ignore_flow_level"} {
		if get(properties, "flow_table_prop_layout", name) != 1 {
			t.Fatalf("missing FDB %s", name)
		}
	}
}

func TestMeterObjectMalformedCommands(t *testing.T) {
	for _, tc := range []struct {
		name          string
		size, offset  int
		value, status byte
	}{
		{"short", 143, 0, 0, 0x50}, {"long", 145, 0, 0, 0x50},
		{"unknown type", 144, 7, 0x25, 3}, {"alias", 144, 12, 0x80, 3},
		{"range limit", 144, 12, 14, 3}, {"UID", 144, 3, 1, 3},
		{"unknown PD", 144, 35, 255, 5}, {"reserved", 144, 80, 1, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, _, _ := packetFixture(t)
			in := make([]byte, tc.size)
			in[7] = meterObjectType
			in[35] = 1
			in[tc.offset] = tc.value
			out := firmware(t, m, 0xa00, in, 16)
			if out[0] != tc.status || len(m.meters) != 0 {
				t.Fatalf("status=%x objects=%d", out[0], len(m.meters))
			}
		})
	}
}

func TestMeterASOSecondSlotAndPDIsolation(t *testing.T) {
	m, _, _ := packetFixture(t)
	id := createMeter(t, m, 1, 0)
	sq := m.objects[resourceKey{0x904, 1}]
	first := meterWQE(id)
	if !m.writeMeterASO(sq, first) {
		t.Fatal("first slot")
	}
	second := meterWQE(id)
	copy(second[96:], second[64:96])
	clear(second[64:96])
	binary.BigEndian.PutUint64(second[56:64], 0x80ffffff)
	second[105] = 3
	if !m.writeMeterASO(sq, second) {
		t.Fatal("second slot")
	}
	if !bytes.Equal(m.meters[id].data[:32], first[64:96]) || !bytes.Equal(m.meters[id].data[32:], second[96:]) {
		t.Fatal("slots not isolated")
	}
	before := m.meters[id].data
	set(sq.context[48:], "wq", "pd", 2)
	if m.writeMeterASO(sq, first) || m.meters[id].data != before {
		t.Fatal("cross-PD update")
	}
}

func TestMeterASOInvalidWQEErrorCompletion(t *testing.T) {
	m, mem, _ := packetFixture(t)
	id := createMeter(t, m, 1, 0)
	w := meterWQE(id)
	w[29] = 0x22
	copy(mem.data[0x50000:], w)
	binary.BigEndian.PutUint32(mem.data[0x30014:], 2)
	sq := m.objects[resourceKey{0x904, 1}]
	if ok, err := m.transmit(1, sq); err != nil || ok {
		t.Fatalf("invalid WQE: %v %v", ok, err)
	}
	if get(sq.context, "sqc", "state") != 3 || m.cqs[1].producer != 1 || mem.data[0x40000+63]&0xf0 != 0xd0 || !allZero(m.meters[id].data[:]) {
		t.Fatal("invalid WQE did not fail atomically with error CQE")
	}
}

func TestMeterFlowCounterLifetime(t *testing.T) {
	m, _, _, counter, _ := meterFlowFixture(t)
	in := make([]byte, 16)
	binary.BigEndian.PutUint32(in[8:], counter)
	if out := firmware(t, m, 0x93a, in, 16); out[0] != 6 {
		t.Fatal("freed referenced counter")
	}
	for table, ft := range m.tables {
		for index, entry := range ft.entries {
			if entry.counter != counter {
				continue
			}
			del := make([]byte, 64)
			del[16] = 4
			binary.BigEndian.PutUint32(del[20:], table)
			binary.BigEndian.PutUint32(del[32:], index)
			mustCommand(t, m, 0x938, del)
		}
	}
	mustCommand(t, m, 0x93a, in)
	if len(m.flowCounters) != 0 {
		t.Fatal("counter leaked")
	}
}
