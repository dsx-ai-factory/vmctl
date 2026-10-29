// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"testing"

	"github.com/nvidia-dev/vmctl/devices/mlx5/internal/limits"
)

type testLink struct {
	tx, rx  [][]byte
	blocked bool
}

func (l *testLink) TryTransmit(b []byte) bool {
	if l.blocked {
		return false
	}
	l.tx = append(l.tx, bytes.Clone(b))
	return true
}
func (l *testLink) TryReceive() ([]byte, bool) {
	if len(l.rx) == 0 {
		return nil, false
	}
	b := l.rx[0]
	l.rx = l.rx[1:]
	return b, true
}

func mustCommand(t *testing.T, m *Model, op uint16, in []byte) uint32 {
	t.Helper()
	out := firmware(t, m, op, in, 16)
	if out[0] != 0 {
		t.Fatalf("opcode %x: status %x", op, out[0])
	}
	return binary.BigEndian.Uint32(out[8:12]) & 0xffffff
}

func packetFixture(t *testing.T) (*Model, *memory, *testLink) {
	t.Helper()
	m, mem := newTestModel(t)
	eq := createTestEQ(t, m)
	writeBE(t, m, 0x2040, uint32(eq)<<24)
	pd := mustCommand(t, m, 0x800, make([]byte, 16))
	in := make([]byte, 272)
	ctx := in[16:80]
	for name, value := range map[string]uint64{"pd": uint64(pd), "qpn": 0xffffff, "lr": 1, "lw": 1, "length64": 1, "mkey_7_0": 0x44} {
		set(ctx, "mkc", name, value)
	}
	mustCommand(t, m, 0x200, in)
	for n := 0; n < 2; n++ {
		in = make([]byte, 280)
		ctx = in[16:80]
		for name, value := range map[string]uint64{"log_cq_size": 2, "uar_page": 2, "c_eqn_or_apu_element": uint64(eq), "dbr_addr": uint64(0x30000 + n*8)} {
			set(ctx, "cqc", name, value)
		}
		binary.BigEndian.PutUint64(in[272:], uint64(0x40000+n*4096))
		mustCommand(t, m, 0x400, in)
	}
	for n := 0; n < 2; n++ {
		in = make([]byte, 280)
		ctx = in[32:]
		layout := "sqc"
		op := uint16(0x904)
		stride := uint64(6)
		if n == 1 {
			layout = "rqc"
			op = 0x908
			stride = 4
		}
		set(ctx, layout, "cqn", uint64(n+1))
		wq := ctx[48:]
		for name, value := range map[string]uint64{"pd": uint64(pd), "uar_page": 2, "wq_type": 1, "log_wq_stride": stride, "log_wq_sz": 2, "dbr_addr": uint64(0x30010 + n*8)} {
			set(wq, "wq", name, value)
		}
		binary.BigEndian.PutUint64(in[272:], uint64(0x50000+n*4096))
		mustCommand(t, m, op, in)
		in = make([]byte, 272)
		in[11] = 1
		set(in[32:], layout, "state", 1)
		mustCommand(t, m, op+1, in)
	}
	link := &testLink{}
	m.SetPacketLink(link)
	return m, mem, link
}

func ethernetFrame() []byte {
	b := make([]byte, 60)
	copy(b[:6], []byte{2, 0, 0, 0, 0, 1})
	copy(b[6:12], []byte{2, 0, 0, 0, 0, 2})
	binary.BigEndian.PutUint16(b[12:14], 0x0806)
	for i := 14; i < len(b); i++ {
		b[i] = byte(i)
	}
	return b
}

func TestSendDMABackpressureAndCompletion(t *testing.T) {
	for _, size := range []int{60, 1572, 9238} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			m, mem, link := packetFixture(t)
			frame := bytes.Repeat([]byte{0x42}, size)
			copy(frame, ethernetFrame())
			copy(mem.data[0x60000:], frame)
			wqe := mem.data[0x50000:0x50040]
			wqe[3] = 0xa
			binary.BigEndian.PutUint32(wqe[4:], 1<<8|3)
			wqe[11] = 8
			binary.BigEndian.PutUint32(wqe[32:], uint32(len(frame)))
			binary.BigEndian.PutUint32(wqe[36:], 0x144)
			binary.BigEndian.PutUint64(wqe[40:], 0x60000)
			binary.BigEndian.PutUint32(mem.data[0x30014:], 1)
			ringSend(t, m, 1)
			var arm [8]byte
			binary.BigEndian.PutUint32(arm[4:], 1)
			if err := m.Write(0x2020, binary.LittleEndian.Uint64(arm[:]), 8); err != nil {
				t.Fatal(err)
			}
			link.blocked = true
			if err := m.HandleEvents(); err != nil {
				t.Fatal(err)
			}
			if len(link.tx) != 0 || m.cqs[1].producer != 0 {
				t.Fatal("completed under backpressure")
			}
			link.blocked = false
			if err := m.HandleEvents(); err != nil {
				t.Fatal(err)
			}
			if len(link.tx) != 1 || !bytes.Equal(link.tx[0], frame) {
				t.Fatal("TX changed packet")
			}
			cqe := mem.data[0x40000:0x40040]
			if cqe[63] != 0 || binary.BigEndian.Uint32(cqe[56:60]) != 0xa000001 || m.MSIXPending() != 8 {
				t.Fatalf("TX completion: %x", cqe)
			}
			if err := m.HandleEvents(); err != nil {
				t.Fatal(err)
			}
			if len(link.tx) != 1 {
				t.Fatal("duplicate TX")
			}
		})
	}
}

func TestInternalSendCompletionWhileLinkDown(t *testing.T) {
	for _, reason := range []string{"physical", "virtual", "disconnected"} {
		t.Run(reason, func(t *testing.T) {
			m, mem, link := packetFixture(t)
			switch reason {
			case "physical":
				m.port.admin = 2
			case "virtual":
				m.port.vportAdmin = 0
			case "disconnected":
				m.SetPacketLink(nil)
			}
			// mlx5e kicks its receive queue with an internal NOP before the
			// interface raises the port. Its completion cannot depend on carrier.
			nop := mem.data[0x50000:0x50040]
			binary.BigEndian.PutUint32(nop[4:], 1<<8|1)
			nop[11] = 8
			frame := ethernetFrame()
			copy(mem.data[0x60000:], frame)
			send := mem.data[0x50040:0x50080]
			send[2], send[3], send[11] = 1, 0xa, 8
			binary.BigEndian.PutUint32(send[4:], 1<<8|3)
			binary.BigEndian.PutUint32(send[32:], uint32(len(frame)))
			binary.BigEndian.PutUint32(send[36:], 0x144)
			binary.BigEndian.PutUint64(send[40:], 0x60000)
			binary.BigEndian.PutUint32(mem.data[0x30014:], 2)
			ringSend(t, m, 1)
			var arm [8]byte
			binary.BigEndian.PutUint32(arm[4:], 1)
			if err := m.Write(0x2020, binary.LittleEndian.Uint64(arm[:]), 8); err != nil {
				t.Fatal(err)
			}
			link.rx = append(link.rx, frame)
			if err := m.HandleEvents(); err != nil {
				t.Fatal(err)
			}
			if m.cqs[1].producer != 1 || m.MSIXPending() != 8 {
				t.Fatal("link down blocked internal send completion")
			}
			remaining := 0
			if reason == "disconnected" {
				remaining = 1 // The detached link is no longer owned by the model.
			}
			if len(link.tx) != 0 || len(link.rx) != remaining {
				t.Fatal("link down allowed packet traffic")
			}
			m.port.admin, m.port.vportAdmin = 1, 2
			m.SetPacketLink(link)
			if err := m.HandleEvents(); err != nil {
				t.Fatal(err)
			}
			if m.cqs[1].producer != 2 || len(link.tx) != 1 || !bytes.Equal(link.tx[0], frame) {
				t.Fatal("link up did not resume packet traffic")
			}
		})
	}
}

func TestReceiveRequiresSteeringAndWritesOnlyPostedQueue(t *testing.T) {
	for _, size := range []int{60, 1572, 9238} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			m, mem, link := packetFixture(t)
			frame := bytes.Repeat([]byte{0x42}, size)
			copy(frame, ethernetFrame())
			wqe := mem.data[0x51000:0x51010]
			binary.BigEndian.PutUint32(wqe[:4], 16384)
			binary.BigEndian.PutUint32(wqe[4:8], 0x144)
			binary.BigEndian.PutUint64(wqe[8:], 0x61000)
			binary.BigEndian.PutUint32(mem.data[0x30018:], 1)
			link.rx = append(link.rx, frame)
			if err := m.HandleEvents(); err != nil {
				t.Fatal(err)
			}
			if m.cqs[2].producer != 0 {
				t.Fatal("received without programmed steering")
			}
			td := mustCommand(t, m, 0x816, make([]byte, 16))
			in := make([]byte, 272)
			set(in[32:], "tirc", "transport_domain", uint64(td))
			set(in[32:], "tirc", "inline_rqn", 1)
			tir := mustCommand(t, m, 0x900, in)
			in = make([]byte, 64)
			in[27] = 3
			table := mustCommand(t, m, 0x930, in)
			in = make([]byte, 1024)
			binary.BigEndian.PutUint32(in[20:], table)
			binary.BigEndian.PutUint32(in[36:], 7)
			in[63] = 1
			copy(in[72:78], bytes.Repeat([]byte{255}, 6))
			group := mustCommand(t, m, 0x933, in)
			in = make([]byte, 840)
			binary.BigEndian.PutUint32(in[20:], table)
			ctx := in[64:]
			set(ctx, "flow_context", "group_id", uint64(group))
			set(ctx, "flow_context", "action", 4)
			set(ctx, "flow_context", "destination_list_size", 1)
			copy(ctx[72:78], frame[:6])
			ctx[768] = 2
			binary.BigEndian.PutUint32(ctx[768:], 2<<24|tir)
			mustCommand(t, m, 0x936, in)
			in = make([]byte, 64)
			binary.BigEndian.PutUint32(in[20:], table)
			mustCommand(t, m, 0x92f, in)
			foreign := bytes.Clone(frame)
			foreign[5] = 9
			link.rx = append(link.rx, foreign, frame)
			if err := m.HandleEvents(); err != nil {
				t.Fatal(err)
			}
			if m.cqs[2].producer != 1 || !bytes.Equal(mem.data[0x61000:0x61000+len(frame)], frame) {
				t.Fatal("RX steering or DMA")
			}
			cqe := mem.data[0x41000:0x41040]
			if cqe[63] != 0x20 || binary.BigEndian.Uint32(cqe[44:48]) != uint32(len(frame)) {
				t.Fatalf("RX CQE %x", cqe)
			}
			// No posted receive WQE remains. Additional frames cannot overwrite it.
			link.rx = append(link.rx, frame)
			if err := m.HandleEvents(); err != nil {
				t.Fatal(err)
			}
			if m.cqs[2].producer != 1 {
				t.Fatal("consumed unposted receive")
			}
		})
	}
}

func TestReceiveScattersAcrossFlaggedBuffers(t *testing.T) {
	for _, flags := range []uint32{0, 1 << 31} {
		t.Run(fmt.Sprintf("flags-%x", flags), func(t *testing.T) {
			m, mem, _ := packetFixture(t)
			rq := m.objects[resourceKey{0x908, 1}]
			rq.ring.logStride = 6
			// mlx5e posts four fragments for MTU 9216, with the start-padding
			// flag in bit 31 of each byte_count. That flag is not capacity.
			capacities := []int{1664, 2048, 2048, 3478}
			frame := make([]byte, 9238)
			for i := range frame {
				frame[i] = byte(i % 251)
			}
			copy(frame, ethernetFrame())
			set(rq.context, "rqc", "vsd", 1)
			for i, capacity := range capacities {
				address := 0x61000 + i*0x3000
				copy(mem.data[address:address+0x3000], bytes.Repeat([]byte{0xa5}, 0x3000))
				ds := mem.data[0x51000+i*16 : 0x51000+(i+1)*16]
				binary.BigEndian.PutUint32(ds, flags|uint32(capacity))
				binary.BigEndian.PutUint32(ds[4:], 0x144)
				binary.BigEndian.PutUint64(ds[8:], uint64(address))
			}
			binary.BigEndian.PutUint32(mem.data[0x30018:], 1)
			if _, err := m.receive(rq, frame, 0xffffff); err != nil {
				t.Fatal(err)
			}
			offset := 0
			for i, capacity := range capacities {
				address := 0x61000 + i*0x3000
				if !bytes.Equal(mem.data[address:address+capacity], frame[offset:offset+capacity]) {
					t.Fatalf("receive fragment %d differs from the packet", i)
				}
				if !bytes.Equal(mem.data[address+capacity:address+0x3000], bytes.Repeat([]byte{0xa5}, 0x3000-capacity)) {
					t.Fatalf("receive DMA exceeded fragment %d capacity", i)
				}
				offset += capacity
			}
			cqe := mem.data[0x41000:0x41040]
			if cqe[63] != 0x20 || binary.BigEndian.Uint32(cqe[44:48]) != uint32(len(frame)) || rq.consumer != 1 {
				t.Fatalf("scattered receive completion: %x", cqe)
			}
		})
	}
}

func TestSendRejectsForeignMemoryKey(t *testing.T) {
	m, mem, link := packetFixture(t)
	wqe := mem.data[0x50000:0x50040]
	wqe[3] = 0xa
	binary.BigEndian.PutUint32(wqe[4:], 1<<8|3)
	wqe[11] = 8
	binary.BigEndian.PutUint32(wqe[32:], 60)
	binary.BigEndian.PutUint32(wqe[36:], 0x145)
	binary.BigEndian.PutUint64(wqe[40:], 0x60000)
	binary.BigEndian.PutUint32(mem.data[0x30014:], 1)
	ringSend(t, m, 1)
	if err := m.HandleEvents(); err != nil {
		t.Fatal(err)
	}
	if len(link.tx) != 0 || mem.data[0x4003f] != 0xd0 || get(m.objects[resourceKey{0x904, 1}].context, "sqc", "state") != 3 {
		t.Fatal("foreign memory key accepted")
	}
}

func TestTCPSegmentationChecksumsSequenceAndFlags(t *testing.T) {
	for _, tc := range []struct{ payload, mss int }{{3000, 1400}, {20000, 8960}} {
		t.Run(fmt.Sprint(tc.mss), func(t *testing.T) {
			packet := make([]byte, 14+20+20+tc.payload)
			binary.BigEndian.PutUint16(packet[12:], 0x800)
			ip := packet[14:]
			ip[0] = 0x45
			ip[8] = 64
			ip[9] = 6
			copy(ip[12:], []byte{192, 0, 2, 1, 192, 0, 2, 2})
			tcp := packet[34:]
			tcp[12] = 0x50
			tcp[13] = 0x19
			binary.BigEndian.PutUint32(tcp[4:], 9000)
			for i := 54; i < len(packet); i++ {
				packet[i] = byte(i & 255)
			}
			segments, ok := segmentTCP(packet, tc.mss)
			if !ok || len(segments) != 3 {
				t.Fatal("segmentation failed")
			}
			var payload []byte
			for i, frame := range segments {
				if checksum(frame[14:34], 0) != 0 {
					t.Fatal("invalid IP checksum")
				}
				sum := uint32(len(frame)-34) + 6 + uint32(^checksum(frame[26:34], 0))
				if checksum(frame[34:], sum) != 0 {
					t.Fatal("invalid TCP checksum")
				}
				if binary.BigEndian.Uint32(frame[38:42]) != 9000+uint32(i*tc.mss) {
					t.Fatal("invalid TCP sequence")
				}
				if i < 2 && frame[47]&9 != 0 || i == 2 && frame[47]&9 != 9 {
					t.Fatal("invalid terminal flags")
				}
				payload = append(payload, frame[54:]...)
			}
			if !bytes.Equal(payload, packet[54:]) {
				t.Fatal("segmentation changed payload")
			}
			if _, ok := segmentTCP(packet, limits.MaxFrame); ok {
				t.Fatal("segmentation exceeds maximum frame including headers")
			}
		})
	}
}

func TestLinuxFlowTableUnionUses64ByteCommand(t *testing.T) {
	m, _ := newTestModel(t)
	m.initialized = true
	// The final context union occupies 16 bytes regardless of its active member.
	// Byte 27 is log_size; byte 25 is level, independent of our field helpers.
	in := make([]byte, 64)
	in[25] = 67
	in[27] = 3
	out := firmware(t, m, 0x930, in, 16)
	if out[0] != 0 || out[11] != 1 {
		t.Fatalf("Linux CREATE_FLOW_TABLE: %x", out)
	}
	if wireLayouts["create_flow_table_in"].size != 64 || wireLayouts["flow_table_context"].size != 40 {
		t.Fatal("flow table union enlarged the wire layout")
	}
	out = firmware(t, m, 0x930, make([]byte, 63), 16)
	if out[0] != 0x50 || len(m.tables) != 1 {
		t.Fatal("short flow table command changed state")
	}
}

func TestResourceDependenciesPreventPrematureDestruction(t *testing.T) {
	m, _, _ := packetFixture(t)
	for _, op := range []uint16{0x801, 0x803, 0x302, 0x401} {
		in := make([]byte, 16)
		in[11] = 1
		if op == 0x803 {
			in[11] = 2
		}
		out := firmware(t, m, op, in, 16)
		if out[0] != 6 {
			t.Fatalf("resource %x destroyed with users: %x", op, out)
		}
	}
}

func TestDestroyLastRootFlowTableAllowsHCATeardown(t *testing.T) {
	m, _ := newTestModel(t)
	m.enabled, m.initialized, m.issi = true, true, 1
	table := mustCommand(t, m, 0x930, make([]byte, 64))
	in := make([]byte, 64)
	binary.BigEndian.PutUint32(in[20:], table)
	mustCommand(t, m, 0x92f, in)
	// Linux destroys the last root table without a separate SET_ROOT command.
	// An empty table must be removable so unbind can tear down the HCA.
	mustCommand(t, m, 0x931, in)
	if m.rootTable != 0 || len(m.tables) != 0 {
		t.Fatal("destroyed root table remains selected")
	}
	mustCommand(t, m, 0x103, make([]byte, 16))
	mustCommand(t, m, 0x105, make([]byte, 16))
	mustCommand(t, m, 0x104, make([]byte, 16))
}

func TestStockDriverSixteenBlockSendWQE(t *testing.T) {
	m, mem, link := packetFixture(t)
	sq := m.objects[resourceKey{0x904, 1}]
	sq.ring.logSize = 5
	frame := ethernetFrame()
	copy(mem.data[0x60000:], frame)
	wqe := mem.data[0x50000:0x50400]
	wqe[3] = 0xa
	binary.BigEndian.PutUint32(wqe[4:], 1<<8|63)
	wqe[11] = 8
	binary.BigEndian.PutUint32(wqe[32:], uint32(len(frame)))
	binary.BigEndian.PutUint32(wqe[36:], 0x144)
	binary.BigEndian.PutUint64(wqe[40:], 0x60000)
	binary.BigEndian.PutUint32(mem.data[0x30014:], 16)
	ringSend(t, m, 1)
	if err := m.HandleEvents(); err != nil {
		t.Fatal(err)
	}
	if len(link.tx) != 1 || !bytes.Equal(link.tx[0], frame) || sq.consumer != 16 {
		t.Fatal("sixteen-block WQE failed")
	}
	caps := generalCaps()
	if binary.BigEndian.Uint16(caps[82:84]) != 1024 {
		t.Fatal("SQ WQE limit is below the stock driver's requirement")
	}
}

func FuzzFirmwareDispatchBounds(f *testing.F) {
	for _, op := range []uint16{0x100, 0x109, 0x200, 0x301, 0x400, 0x750, 0x754, 0x755, 0x770, 0x805, 0x900, 0x904, 0x908, 0x916, 0x930, 0x933, 0x936} {
		seed := make([]byte, 1024)
		binary.BigEndian.PutUint16(seed, op)
		f.Add(seed, uint16(1024))
	}
	f.Fuzz(func(t *testing.T, input []byte, outputSize uint16) {
		if len(input) < 16 || len(input) > 8192 {
			return
		}
		output := make([]byte, 8+int(outputSize)%8192)
		m, _ := newTestModel(t)
		m.enabled = true
		m.initialized = true
		m.issi = 1
		if err := m.dispatch(input, output); err != nil {
			t.Fatal(err)
		}
	})
}

func TestStockDriverDropRQUsesDefaultPDWithoutGrantingMemory(t *testing.T) {
	m, _, _ := packetFixture(t)
	in := make([]byte, 280)
	ctx := in[32:]
	set(ctx, "rqc", "cqn", 1)
	wq := ctx[48:]
	set(wq, "wq", "wq_type", 1)
	set(wq, "wq", "log_wq_stride", 4)
	set(wq, "wq", "dbr_addr", 0x30020)
	binary.BigEndian.PutUint64(in[272:], 0x52000)
	rq := mustCommand(t, m, 0x908, in)
	if rq != 2 || m.keyAllows(0x144, 0, true) {
		t.Fatal("drop RQ acquired another PD's memory")
	}
}

func ringSend(t *testing.T, m *Model, id uint32) {
	t.Helper()
	var db [8]byte
	binary.BigEndian.PutUint32(db[4:], id<<8|1)
	if err := m.Write(0x2800, binary.LittleEndian.Uint64(db[:]), 8); err != nil {
		t.Fatal(err)
	}
}
