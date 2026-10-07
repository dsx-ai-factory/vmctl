// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/binary"
	"fmt"
	"testing"
)

func vfQueueFixture(t *testing.T, pf *Model, mem *memory, index uint16) (*Model, byte, uint32) {
	t.Helper()
	enable := make([]byte, 16)
	binary.BigEndian.PutUint16(enable[10:], index+1)
	mustCommand(t, pf, 0x104, enable)
	vf, err := pf.NewVF(index, mem)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(vf.Close)
	eq := createTestEQ(t, vf)
	pd := mustCommand(t, vf, 0x800, make([]byte, 16))
	return vf, eq, pd
}

// These allocation-only requests reuse backing pages: the tests never arm the
// queues or submit packets. All resources go through the firmware dispatcher.
func vfCQRequest(eq byte) []byte {
	in := make([]byte, 280)
	for name, value := range map[string]uint64{
		"log_cq_size": 2, "uar_page": 2,
		"c_eqn_or_apu_element": uint64(eq), "dbr_addr": 0x30000,
	} {
		set(in[16:80], "cqc", name, value)
	}
	binary.BigEndian.PutUint64(in[272:], 0x40000)
	return in
}

func vfWorkQueueRequest(kind uint16, pd, cq uint32) []byte {
	in := make([]byte, 280)
	layout, stride := "sqc", uint64(6)
	if kind == 0x908 {
		layout, stride = "rqc", 4
	}
	set(in[32:], layout, "cqn", uint64(cq))
	for name, value := range map[string]uint64{
		"pd": uint64(pd), "uar_page": 2, "wq_type": 1,
		"log_wq_stride": stride, "log_wq_sz": 2, "dbr_addr": 0x30010,
	} {
		set(in[80:], "wq", name, value)
	}
	binary.BigEndian.PutUint64(in[272:], 0x50000)
	return in
}

func TestVFEightChannelReplacement(t *testing.T) {
	pf, mem := newTestModel(t)
	if err := pf.DeclareVFs(32); err != nil {
		t.Fatal(err)
	}
	pf.enabled, pf.initialized = true, true
	for _, index := range []uint16{3, 6, 31} {
		t.Run(fmt.Sprintf("vf%d", index), func(t *testing.T) {
			vf, eq, pd := vfQueueFixture(t, pf, mem, index)
			cqIn := vfCQRequest(eq)
			dropCQ := mustCommand(t, vf, 0x400, cqIn)
			mustCommand(t, vf, 0x908, vfWorkQueueRequest(0x908, pd, dropCQ))
			type channelQueue struct {
				kind   uint16
				id, cq uint32
			}
			open := func() []channelQueue {
				var queues []channelQueue
				for range 8 {
					// RX, TX, control and asynchronous control queues.
					for _, kind := range []uint16{0x908, 0x904, 0x904, 0x904} {
						cq := mustCommand(t, vf, 0x400, cqIn)
						id := mustCommand(t, vf, kind, vfWorkQueueRequest(kind, pd, cq))
						queues = append(queues, channelQueue{kind, id, cq})
					}
				}
				return queues
			}
			closeQueues := func(queues []channelQueue) {
				for _, q := range queues {
					in := make([]byte, 16)
					binary.BigEndian.PutUint32(in[8:], q.id)
					mustCommand(t, vf, q.kind+2, in)
					binary.BigEndian.PutUint32(in[8:], q.cq)
					mustCommand(t, vf, 0x401, in)
				}
			}
			current := open()
			for range 10 {
				// Linux opens replacement channels before closing the old set.
				next := open()
				if len(vf.cqs) != 65 || len(vf.objects) != 65 {
					t.Fatalf("overlapping channels: CQs=%d work queues=%d, want 65 each", len(vf.cqs), len(vf.objects))
				}
				closeQueues(current)
				if len(vf.cqs) != 33 || len(vf.objects) != 33 {
					t.Fatalf("retired channels leaked: CQs=%d work queues=%d", len(vf.cqs), len(vf.objects))
				}
				current = next
			}
			closeQueues(current)
			if len(vf.cqs) != 1 || len(vf.objects) != 1 {
				t.Fatal("channel teardown did not leave only the drop queue")
			}
		})
	}
}

func TestVFQueueCapacityAndIsolation(t *testing.T) {
	for _, tc := range []struct {
		name     string
		kind     uint16
		cap      string
		required int
	}{
		{"CQ", 0x400, "log_max_cq", 1 + 2*MSIXVectors*4},
		{"SQ", 0x904, "log_max_sq", 2 * MSIXVectors * 3},
		{"RQ", 0x908, "log_max_rq", 1 + 2*MSIXVectors},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pf, mem := newTestModel(t)
			if err := pf.DeclareVFs(32); err != nil {
				t.Fatal(err)
			}
			pf.enabled, pf.initialized = true, true
			// Leave VF31 full while allocating VF6 on the same PF.
			for _, index := range []uint16{31, 6} {
				vf, eq, pd := vfQueueFixture(t, pf, mem, index)
				caps := firmware(t, vf, 0x100, make([]byte, 16), 4112)
				if caps[0] != 0 {
					t.Fatalf("query capabilities: status %#x", caps[0])
				}
				capacity := 1 << get(caps[16:], "cmd_hca_cap", tc.cap)
				in := vfCQRequest(eq)
				removeOp := uint16(0x401)
				if tc.kind != 0x400 {
					cq := mustCommand(t, vf, 0x400, in)
					in = vfWorkQueueRequest(tc.kind, pd, cq)
					removeOp = tc.kind + 2
				}
				for n := 1; n <= tc.required; n++ {
					mustCommand(t, vf, tc.kind, in)
				}
				if capacity < tc.required {
					t.Fatalf("VF%d advertises %d %ss, need %d", index, capacity, tc.name, tc.required)
				}
				for n := tc.required + 1; n <= capacity; n++ {
					mustCommand(t, vf, tc.kind, in)
				}
				if out := firmware(t, vf, tc.kind, in, 16); out[0] != 0xf {
					t.Fatalf("VF%d exceeded advertised %s capacity %d: status %#x", index, tc.name, capacity, out[0])
				}
				for range 10 {
					remove := make([]byte, 16)
					binary.BigEndian.PutUint32(remove[8:], uint32(capacity/2))
					mustCommand(t, vf, removeOp, remove)
					if id := mustCommand(t, vf, tc.kind, in); id != uint32(capacity/2) {
						t.Fatalf("VF%d reused %s ID %d, want %d", index, tc.name, id, capacity/2)
					}
				}
			}
		})
	}
}
