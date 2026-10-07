// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"testing"

	"github.com/nvidia-dev/vmctl/devices/mlx5/internal/statistics"
)

func TestStockDriverSwitchdevSlowFDBLevel(t *testing.T) {
	m, _ := sfManager(t)
	// Captured stock mlx5 CREATE_FLOW_TABLE: FDB slow path is level 185.
	in, err := hex.DecodeString("09300000000000000000000000000000040000000000000000b90010000000000000000000000000000000000000000000000000000000000000000000000000")
	if err != nil {
		t.Fatal(err)
	}
	mustCommand(t, m, 0x930, in)
	in[16] = 0
	if out := firmware(t, m, 0x930, in, 16); out[0] != 3 {
		t.Fatal("expanded FDB levels leaked into NIC table validation")
	}
}

// Program the same source-port/SQ FDB rules used by the stock representor
// driver. The firmware wire commands, rather than private table insertion,
// exercise table ownership and match validation as well as packet routing.
func switchTestTable(t *testing.T, m *Model, kind byte) (uint32, uint32) {
	t.Helper()
	in := make([]byte, 64)
	in[16], in[27] = kind, 3
	table := mustCommand(t, m, 0x930, in)
	in = make([]byte, 1024)
	in[16] = kind
	binary.BigEndian.PutUint32(in[20:], table)
	binary.BigEndian.PutUint32(in[36:], 7)
	in[63] = 2
	// match_criteria starts at byte 64; misc_parameters at another 64.
	binary.BigEndian.PutUint32(in[128:], 0xffffff)
	binary.BigEndian.PutUint16(in[134:], 0xffff)
	group := mustCommand(t, m, 0x933, in)
	in = make([]byte, 64)
	in[16] = kind
	binary.BigEndian.PutUint32(in[20:], table)
	mustCommand(t, m, 0x92f, in)
	return table, group
}

func switchTestRule(t *testing.T, m *Model, table, group, index uint32, source uint16, sqn uint32, destKind byte, dest uint32) {
	t.Helper()
	in := make([]byte, 840)
	in[16] = m.tables[table].kind
	binary.BigEndian.PutUint32(in[20:], table)
	binary.BigEndian.PutUint32(in[32:], index)
	ctx := in[64:]
	set(ctx, "flow_context", "group_id", uint64(group))
	set(ctx, "flow_context", "action", 4)
	set(ctx, "flow_context", "flow_tag", 0xffffff)
	set(ctx, "flow_context", "destination_list_size", 1)
	match := section(ctx, "flow_context", "match_value")
	binary.BigEndian.PutUint32(match[64:], sqn)
	binary.BigEndian.PutUint16(match[70:], source)
	binary.BigEndian.PutUint32(ctx[768:], uint32(destKind)<<24|dest)
	mustCommand(t, m, 0x936, in)
}

func TestNativeSFRepresentorForwardingAndIsolation(t *testing.T) {
	m, mem, uplink := packetFixture(t)
	m.sfSupported = true
	m.switchID = 1
	for i := uint16(0); i < 2; i++ {
		mustCommand(t, m, 0x113, sfRequest(0x8000+i, 16))
		mustCommand(t, m, 0x104, sfRequest(0x8000+i, 16))
		mustCommand(t, m.sfs[i].model, 0x104, make([]byte, 16))
		m.sfs[i].model.initialized = true
	}
	fdb, group := switchTestTable(t, m, 4)
	switchTestRule(t, m, fdb, group, 0, 0, 7, 0, 0x8000)
	switchTestRule(t, m, fdb, group, 1, 0x8000, 0, 0, 0)
	switchTestRule(t, m, fdb, group, 2, 0, 9, 0, 0xffff)
	frame := ethernetFrame()
	for _, packet := range []switchPacket{{source: 0, sqn: 8, frame: frame}, {source: 0x8001, sqn: 7, frame: frame}} {
		if _, err := m.forwardSwitch(packet); err != nil {
			t.Fatal(err)
		}
	}
	link := m.sfs[0].model.link.(*sfPacketLink)
	if len(link.rx) != 0 {
		t.Fatal("unmatched source port or SQ reached an SF")
	}
	if ok, err := m.forwardSwitch(switchPacket{source: 0, sqn: 7, frame: frame}); err != nil || !ok {
		t.Fatalf("representor transmit: %v", err)
	}
	if got, ok := link.TryReceive(); !ok || !bytes.Equal(got, frame) {
		t.Fatal("representor TX did not reach its SF")
	}
	if len(m.sfs[1].model.link.(*sfPacketLink).rx) != 0 {
		t.Fatal("representor TX leaked to a peer SF")
	}
	// A lightweight SF has acquired its HCA but has not initialized Ethernet.
	// Sending to it must not fill a queue that blocks unrelated switch traffic.
	m.sfs[0].model.initialized = false
	for range 129 {
		if ok, err := m.forwardSwitch(switchPacket{source: 0, sqn: 7, frame: frame}); err != nil || !ok {
			t.Fatalf("uninitialized SF blocked the switch: %v", err)
		}
	}
	if len(link.rx) != 0 {
		t.Fatal("uninitialized SF accumulated packets")
	}
	m.sfs[0].model.initialized = true
	// SF transmit is delivered only to the PF receive queue selected by the
	// representor's source-vport rule, preserving normal mlx5 CQ/DMA handling.
	td := mustCommand(t, m, 0x816, make([]byte, 16))
	in := make([]byte, 272)
	set(in[32:], "tirc", "transport_domain", uint64(td))
	set(in[32:], "tirc", "inline_rqn", 1)
	tir := mustCommand(t, m, 0x900, in)
	nic, nicGroup := switchTestTable(t, m, 0)
	switchTestRule(t, m, nic, nicGroup, 0, 0x8000, 0, 2, tir)
	wqe := mem.data[0x51000:0x51010]
	binary.BigEndian.PutUint32(wqe, 2048)
	binary.BigEndian.PutUint32(wqe[4:], 0x144)
	binary.BigEndian.PutUint64(wqe[8:], 0x61000)
	binary.BigEndian.PutUint32(mem.data[0x30018:], 1)
	if !link.TryTransmit(frame) {
		t.Fatal("SF transmit blocked")
	}
	if err := m.HandleEvents(); err != nil {
		t.Fatal(err)
	}
	if m.cqs[2].producer != 1 || !bytes.Equal(mem.data[0x61000:0x61000+len(frame)], frame) {
		t.Fatal("SF packet did not reach its representor receive queue")
	}
	var cqe [64]byte
	if err := m.ringTransfer(m.cqs[2].ring, 0, cqe[:], false); err != nil {
		t.Fatal(err)
	}
	// mlx5e_rep_tc_receive interprets this field as the flow tag. A queue
	// number here selects a nonexistent TC mapping and drops the packet.
	if tag := binary.BigEndian.Uint32(cqe[56:60]) & 0xffffff; tag != 0xffffff {
		t.Fatalf("representor receive flow tag: got %x, want ffffff", tag)
	}
	uplink.blocked = true
	c := &statistics.Collection{}
	m.SetStatistics(c)
	if ok, err := m.forwardSwitch(switchPacket{source: 0, sqn: 9, frame: frame}); err != nil || !ok {
		t.Fatalf("uplink backpressure: consumed=%v error=%v", ok, err)
	}
	if got := c.Snapshot()["pf"]["queue_full_drops"]; got != 1 {
		t.Fatalf("uplink backpressure was not dropped and counted: queue_full_drops=%d", got)
	}
	uplink.blocked = false
	if ok, err := m.forwardSwitch(switchPacket{source: 0, sqn: 9, frame: frame}); err != nil || !ok {
		t.Fatalf("uplink forwarding: %v", err)
	}
	if len(uplink.tx) != 1 || !bytes.Equal(uplink.tx[0], frame) {
		t.Fatal("uplink changed packet")
	}
}

// Regression for HANDOFF.md Finding 1: two VMaaS guests on different mock
// hosts lost 173-306 frames per iperf run on the host-VF -> DPU-representor
// hop, with no interface, qdisc, or OVS drop counter moving anywhere along
// the path. forwardSwitch used to treat any receive() outcome as delivered
// and discard the switchPacket with no accounting anywhere, which is what
// this test originally guarded against by asserting the frame was instead
// held for retry. That hold-and-retry replacement later proved actively
// harmful under concurrent flows (see
// TestSwitchRoundRobinsAcrossFlowsInsteadOfDrainingOneFirst and PR #210's
// mlx5 real-hardware findings): a destination
// that is only briefly unarmed could still take tens of seconds to drain a
// backlog built up behind one held frame, which TCP reads as sustained loss.
// receive() already counts this against statistics.RXNoBuffer (and the
// guest-visible Q counter, if one is bound) on its very first attempt,
// which is what actually fixes the original bug: the drop is visible,
// exactly like real hardware's rx_out_of_buffer. Holding and retrying
// indefinitely added nothing to that visibility. So the switch must behave
// like the direct external-link ingress path a few lines below in
// events.go already does: drop promptly, once, with the drop counted.
func TestSwitchDropsManagerVportDeliveryDuringRQStarvation(t *testing.T) {
	m, _, _ := packetFixture(t)
	c := &statistics.Collection{}
	m.SetStatistics(c)
	m.sfSupported = true
	fdb, group := switchTestTable(t, m, 4)
	switchTestRule(t, m, fdb, group, 0, 0, 7, 0, 0)
	td := mustCommand(t, m, 0x816, make([]byte, 16))
	in := make([]byte, 272)
	set(in[32:], "tirc", "transport_domain", uint64(td))
	set(in[32:], "tirc", "inline_rqn", 1)
	tir := mustCommand(t, m, 0x900, in)
	nic, nicGroup := switchTestTable(t, m, 0)
	switchTestRule(t, m, nic, nicGroup, 0, 0, 7, 2, tir)
	frame := ethernetFrame()

	// No WQE has been posted: the producer doorbell stays at its zero default,
	// so the RQ is starved exactly as in the reported loss.
	if !m.enqueueSwitch(0, 7, frame) {
		t.Fatal("switch queue rejected the first frame")
	}
	if err := m.HandleEvents(); err != nil {
		t.Fatal(err)
	}
	if len(m.pendingSwitchPackets()) != 0 {
		t.Fatalf("starved RQ held the frame instead of dropping it promptly: queue depth %d", len(m.pendingSwitchPackets()))
	}
	if m.cqs[2].producer != 0 {
		t.Fatal("dropped frame produced a completion")
	}
	if got := c.Snapshot()["pf"]["rx_no_buffer_drops"]; got != 1 {
		t.Fatalf("rx_no_buffer_drops = %d, want 1: the drop must be counted, not silent", got)
	}
}

// Regression for the concurrent-stream collapse found testing PR #210 on
// real mlx5 hardware: with one shared switchPackets FIFO, a large backlog on
// one flow made every unrelated flow queued behind it wait its entire
// length before getting a turn, not just a proportional share of dispatch
// time. Combined with a destination that was briefly unable to accept
// delivery (fixed separately - see TestSwitchDropsManagerVportDeliveryDuringRQStarvation),
// this produced sustained, system-wide stalls that TCP read as loss,
// collapsing aggregate throughput under concurrent streams far below what a
// single stream alone achieved. Per-flow queues fix the ordering half of
// this: an unrelated flow must not wait behind another flow's entire
// backlog, even once nothing can hold indefinitely anymore.
func TestSwitchRoundRobinsAcrossFlowsInsteadOfDrainingOneFirst(t *testing.T) {
	m, _, _ := packetFixture(t)
	// No steering rules are programmed, so every packet is an immediate,
	// side-effect-free SwitchNoMatch consume: only dispatch order matters
	// here, not delivery.
	busy := ethernetFrame()
	quiet := ethernetFrame()
	quiet[7] = 0xaa // distinct source MAC: a different flow key than busy's frame.

	const busyBacklog = 100
	for i := 0; i < busyBacklog; i++ {
		if !m.enqueueSwitch(0, 0, busy) {
			t.Fatalf("switch queue rejected packet %d of the busy flow", i)
		}
	}
	if !m.enqueueSwitch(0, 0, quiet) {
		t.Fatal("switch queue rejected the quiet flow's frame")
	}

	// A single FIFO would drain the busy flow's entire backlog - enqueued
	// first - before ever reaching the quiet flow's one packet. Round-robin
	// service must reach it far sooner: within its first couple of turns.
	for i := 0; i < 2; i++ {
		if _, err := (packetWork{model: m, kind: workSwitch}).run(); err != nil {
			t.Fatal(err)
		}
	}
	if len(m.pendingSwitchPackets()) != busyBacklog-1 {
		t.Fatalf("quiet flow's frame waited behind the busy flow's entire backlog: depth %d, want %d", len(m.pendingSwitchPackets()), busyBacklog-1)
	}
}

func TestRepresentorTransmitDoesNotDependOnUplinkCarrier(t *testing.T) {
	for _, state := range []string{"physical-down", "virtual-down"} {
		t.Run(state, func(t *testing.T) {
			m, mem, uplink := packetFixture(t)
			m.sfSupported, m.switchID = true, 1
			mustCommand(t, m, 0x113, sfRequest(SFBaseID, 16))
			mustCommand(t, m, 0x104, sfRequest(SFBaseID, 16))
			child := m.sfs[0].model
			mustCommand(t, child, 0x104, make([]byte, 16))
			child.initialized = true
			fdb, group := switchTestTable(t, m, 4)
			switchTestRule(t, m, fdb, group, 0, 0, 1, 0, SFBaseID)
			switchTestRule(t, m, fdb, group, 1, 0, 2, 0, 0xffff)
			if state == "physical-down" {
				m.port.admin = 2
			} else {
				m.port.vportAdmin = 0
			}
			frame := ethernetFrame()
			copy(mem.data[0x60000:], frame)
			wqe := mem.data[0x50000:0x50040]
			wqe[3], wqe[11] = 0xa, 8
			binary.BigEndian.PutUint32(wqe[4:], 1<<8|3)
			binary.BigEndian.PutUint32(wqe[32:], uint32(len(frame)))
			binary.BigEndian.PutUint32(wqe[36:], 0x144)
			binary.BigEndian.PutUint64(wqe[40:], 0x60000)
			binary.BigEndian.PutUint32(mem.data[0x30014:], 1)
			sq := m.objects[resourceKey{0x904, 1}]
			if progress, err := m.transmit(1, sq); err != nil || !progress {
				t.Fatalf("representor stalled behind down uplink: progress=%v wait=%v error=%v", progress, sq.wait, err)
			}
			if len(m.pendingSwitchPackets()) != 1 || m.cqs[1].producer != 1 {
				t.Fatal("representor send did not enqueue and complete")
			}
			if consumed, err := m.forwardSwitch(m.pendingSwitchPackets()[0]); err != nil || !consumed {
				t.Fatalf("representor forwarding: consumed=%v error=%v", consumed, err)
			}
			if got, ok := child.link.TryReceive(); !ok || !bytes.Equal(got, frame) {
				t.Fatal("representor packet did not reach its SF")
			}
			// Internal switching must not bypass the external uplink's policy
			// or let a down destination block unrelated SF traffic.
			if consumed, err := m.forwardSwitch(switchPacket{source: 0, sqn: 2, frame: frame}); err != nil || !consumed || len(uplink.tx) != 0 {
				t.Fatalf("down uplink forwarding: consumed=%v packets=%d error=%v", consumed, len(uplink.tx), err)
			}
			m.port.admin, m.port.vportAdmin = 1, 2
			if consumed, err := m.forwardSwitch(switchPacket{source: 0, sqn: 2, frame: frame}); err != nil || !consumed || len(uplink.tx) != 1 {
				t.Fatalf("restored uplink forwarding: consumed=%v packets=%d error=%v", consumed, len(uplink.tx), err)
			}
		})
	}
}

func TestSFDetachPreservesPeerPackets(t *testing.T) {
	m, _ := sfManager(t)
	for i := uint16(0); i < 2; i++ {
		mustCommand(t, m, 0x113, sfRequest(0x8000+i, 16))
		mustCommand(t, m, 0x104, sfRequest(0x8000+i, 16))
		mustCommand(t, m.sfs[i].model, 0x104, make([]byte, 16))
	}
	fdb, group := switchTestTable(t, m, 4)
	switchTestRule(t, m, fdb, group, 0, 0, 7, 0, 0x8000)
	switchTestRule(t, m, fdb, group, 1, 0, 8, 0, 0x8001)
	for _, p := range []switchPacket{
		{source: 0x8000}, {source: 0x8001}, {sqn: 7}, {sqn: 8},
	} {
		if !m.enqueueSwitch(p.source, p.sqn, ethernetFrame()) {
			t.Fatal("switch queue unexpectedly full")
		}
	}
	mustCommand(t, m, 0x105, sfRequest(0x8000, 16))
	mustCommand(t, m.sfs[0].model, 0x105, make([]byte, 16))
	if len(m.pendingSwitchPackets()) != 2 || m.pendingSwitchPackets()[0].source != 0x8001 || m.pendingSwitchPackets()[1].sqn != 8 {
		t.Fatal("SF detach must discard its packets while retaining peer traffic")
	}
}

func TestSFManagerOwnsEnoughReceiveResourcesForRepresentors(t *testing.T) {
	m, _, _ := packetFixture(t)
	m.sfSupported = true
	m.caps = m.maximumCaps()
	// mlx5e reserves eleven indirect TIRs per vport plus one per possible
	// channel and a PTP TIR, even on single-channel representors.
	capacity := 1 << get(m.caps[:], "cmd_hca_cap", "log_max_tir")
	if capacity < (MaxSFs+2)*(11+MSIXVectors+1) {
		t.Fatal("representor channel budget is exhausted before any SF is created")
	}
	td := mustCommand(t, m, 0x816, make([]byte, 16))
	in := make([]byte, 272)
	set(in[32:], "tirc", "transport_domain", uint64(td))
	set(in[32:], "tirc", "inline_rqn", 1)
	for i := 1; i <= capacity; i++ {
		if got := mustCommand(t, m, 0x900, in); got != uint32(i) {
			t.Fatalf("TIR %d: %d", i, got)
		}
	}
	if out := firmware(t, m, 0x900, in, 16); out[0] != 0xf {
		t.Fatal("TIR allocation exceeded advertised capacity")
	}
	// Each representor owns three steering tables in the parent NIC namespace.
	// Cover the full SF pool as well as the uplink and host representors.
	query := make([]byte, 16)
	binary.BigEndian.PutUint16(query[6:], 7<<1)
	flowCaps := firmware(t, m, 0x100, query, 4112)
	if flowCaps[0] != 0 {
		t.Fatalf("query flow table capacity: %x", flowCaps[0])
	}
	properties := section(flowCaps[16:], "flow_table_nic_cap", "flow_table_properties_nic_receive")
	tableCapacity := 1 << get(properties, "flow_table_prop_layout", "log_max_ft_num")
	if tableCapacity < (MaxSFs+MaxVFs+3)*3 {
		t.Fatal("flow table budget cannot cover all representors")
	}
	in = make([]byte, 64)
	in[27] = 4
	for i := 1; i <= tableCapacity; i++ {
		mustCommand(t, m, 0x930, in)
	}
	if out := firmware(t, m, 0x930, in, 16); out[0] != 0xf {
		t.Fatal("flow table allocation exceeded advertised capacity")
	}
}

func TestSFManagerHasRQTCapacityForMultichannelRepresentors(t *testing.T) {
	m, _, _ := packetFixture(t)
	m.sfSupported = true
	m.caps = m.maximumCaps()
	// mlx5e reserves a direct RQT for each possible channel, plus RSS and
	// PTP tables, even when a representor has only one active channel. The
	// eight-CPU DPF guest exhausted the former 128-table pool at SF 11.
	const channels = MSIXVectors
	const required = (MaxSFs + 2) * (channels + 2)
	in := make([]byte, 276)
	set(in[32:], "rqtc", "rqt_max_size", 1)
	set(in[32:], "rqtc", "rqt_actual_size", 1)
	binary.BigEndian.PutUint32(in[272:], 1) // Existing drop RQ from packetFixture.
	for i := 1; i <= required; i++ {
		mustCommand(t, m, 0x916, in)
	}
	capacity := 1 << get(m.caps[:], "cmd_hca_cap", "log_max_rqt")
	if capacity < required {
		t.Fatalf("RQT capacity %d is below the representor budget %d", capacity, required)
	}
	for i := required + 1; i <= capacity; i++ {
		mustCommand(t, m, 0x916, in)
	}
	if out := firmware(t, m, 0x916, in, 16); out[0] != 0xf {
		t.Fatal("RQT allocation exceeded advertised capacity")
	}
	remove := make([]byte, 16)
	binary.BigEndian.PutUint32(remove[8:], 1)
	mustCommand(t, m, 0x918, remove)
	if got := mustCommand(t, m, 0x916, in); got != 1 {
		t.Fatalf("freed RQT was not reusable: %d", got)
	}
}

func TestRepresentorDoorbellDoesNotProbeEarlierQueues(t *testing.T) {
	m, mem, link := packetFixture(t)
	m.sfSupported = true
	var last uint32
	for i := 2; i <= 33; i++ {
		in := make([]byte, 280)
		copy(in[32:], m.objects[resourceKey{0x904, 1}].context)
		set(in[32:], "sqc", "state", 0)
		if i == 33 {
			set(in[80:], "wq", "dbr_addr", 0x30020)
		}
		binary.BigEndian.PutUint64(in[272:], 0x70000)
		last = mustCommand(t, m, 0x904, in)
		in = make([]byte, 272)
		binary.BigEndian.PutUint32(in[8:], last)
		set(in[32:], "sqc", "state", 1)
		mustCommand(t, m, 0x905, in)
	}
	frame := ethernetFrame()
	copy(mem.data[0x60000:], frame)
	wqe := mem.data[0x70000:0x70040]
	wqe[3] = 0xa
	binary.BigEndian.PutUint32(wqe[4:], last<<8|3)
	binary.BigEndian.PutUint32(wqe[32:], uint32(len(frame)))
	binary.BigEndian.PutUint32(wqe[36:], 0x144)
	binary.BigEndian.PutUint64(wqe[40:], 0x60000)
	binary.BigEndian.PutUint32(mem.data[0x30024:], 1)
	ringSend(t, m, last)
	for range 2 {
		if err := m.HandleEvents(); err != nil {
			t.Fatal(err)
		}
	}
	if len(link.tx) != 1 || !bytes.Equal(link.tx[0], frame) {
		t.Fatal("idle low-numbered queues starved a later representor")
	}
}

func TestSFManagerHasQueueCapacityForAllRepresentors(t *testing.T) {
	// Ethernet channels use RX, TX and internal-control queues. Include the
	// optional asynchronous control queue and each vport's drop RQ/CQ. Bound
	// possible channels by the advertised MSI-X vectors, not guest CPU count.
	const vports = MaxSFs + 2
	for _, tc := range []struct {
		name     string
		kind     uint16
		cap      string
		required int
	}{
		{"CQ", 0x400, "log_max_cq", vports * (1 + MSIXVectors*4)},
		{"SQ", 0x904, "log_max_sq", vports * MSIXVectors * 3},
		{"RQ", 0x908, "log_max_rq", vports * (1 + MSIXVectors)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, _, _ := packetFixture(t)
			m.sfSupported = true
			m.caps = m.maximumCaps()
			in := make([]byte, 280)
			existing := 1
			removeOp := tc.kind + 2
			if tc.kind == 0x400 {
				copy(in[16:80], m.cqs[1].context[:])
				existing = 2
				removeOp = 0x401
			} else {
				copy(in[32:], m.objects[resourceKey{tc.kind, 1}].context)
				layout := "sqc"
				if tc.kind == 0x908 {
					layout = "rqc"
				}
				set(in[32:], layout, "state", 0)
			}
			binary.BigEndian.PutUint64(in[272:], 0x70000)
			for i := existing + 1; i <= tc.required; i++ {
				mustCommand(t, m, tc.kind, in)
			}
			capacity := 1 << get(m.caps[:], "cmd_hca_cap", tc.cap)
			if capacity < tc.required {
				t.Fatalf("capacity %d is below representor budget %d", capacity, tc.required)
			}
			for i := tc.required + 1; i <= capacity; i++ {
				mustCommand(t, m, tc.kind, in)
			}
			if out := firmware(t, m, tc.kind, in, 16); out[0] != 0xf {
				t.Fatal("queue allocation exceeded advertised capacity")
			}
			remove := make([]byte, 16)
			// Free the highest ID before a lower hole: allocation must rewind
			// and reuse the lowest available ID, even after exhaustion.
			for _, id := range []uint32{uint32(capacity), uint32(capacity / 2)} {
				binary.BigEndian.PutUint32(remove[8:], id)
				mustCommand(t, m, removeOp, remove)
			}
			for _, want := range []uint32{uint32(capacity / 2), uint32(capacity)} {
				if got := mustCommand(t, m, tc.kind, in); got != want {
					t.Fatalf("freed queue ID = %d, want lowest free ID %d", got, want)
				}
			}
		})
	}
}

func TestSFMTUChangeCanOverlapCompletionQueues(t *testing.T) {
	m, _, _ := packetFixture(t)
	m.sf = &subfunction{}
	m.caps = m.maximumCaps()
	in := make([]byte, 280)
	copy(in[16:80], m.cqs[1].context[:])
	binary.BigEndian.PutUint64(in[272:], 0x70000)
	// Eight open channels plus eight replacement channels and a drop CQ.
	const needed = 1 + 2*8*4
	for i := 2; i < needed; i++ {
		mustCommand(t, m, 0x400, in)
	}
	if len(m.cqs) != needed {
		t.Fatalf("got %d CQs, want %d", len(m.cqs), needed)
	}
	if capacity := 1 << get(m.caps[:], "cmd_hca_cap", "log_max_cq"); capacity < needed {
		t.Fatalf("advertised CQ capacity %d cannot support MTU reconfiguration", capacity)
	}
	// Closing the old set must make IDs available for the next reconfiguration.
	remove := make([]byte, 16)
	binary.BigEndian.PutUint32(remove[8:], needed)
	mustCommand(t, m, 0x401, remove)
	if id := mustCommand(t, m, 0x400, in); id != needed {
		t.Fatalf("CQ was not reused: %d", id)
	}
}
