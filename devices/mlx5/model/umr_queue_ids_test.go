// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/binary"
	"fmt"
	"testing"
)

func TestUMRCompletionWithManySQs(t *testing.T) {
	for _, devx := range []bool{false, true} {
		for _, umrFirst := range []bool{false, true} {
			for _, count := range []int{255, 256, 320} {
				t.Run(fmt.Sprintf("devx=%t/umr-first=%t/sqs=%d", devx, umrFirst, count), func(t *testing.T) {
					m, mem, _ := packetFixture(t)
					m.sfSupported, m.switchID = true, 1
					var qpn uint32
					if umrFirst {
						qpn = collisionUMRQP(t, m)
					}
					collisionSQs(t, m, count, devx)
					if !umrFirst {
						qpn = collisionUMRQP(t, m)
					}

					in := make([]byte, 272)
					for name, value := range map[string]uint64{"free": 1, "access_mode_1_0": 1, "umr_en": 1, "pd": 1, "qpn": 0xffffff, "mkey_7_0": 0x45, "log_page_size": 12, "translations_octword_size": 1} {
						set(in[16:80], "mkc", name, value)
					}
					key := mustCommand(t, m, 0x200, in)<<8 | 0x45
					w := mem.data[0x70000:0x700c0]
					w[3], w[11], w[16] = 0x25, 8, 0xa0 // signaled, inline, require a free key
					binary.BigEndian.PutUint32(w[4:], qpn<<8|12)
					binary.BigEndian.PutUint32(w[12:], key)
					binary.BigEndian.PutUint16(w[20:], 4)
					binary.BigEndian.PutUint64(w[24:], 1<<29|1<<13|1<<7|1<<6|1<<1|1|1<<17|1<<18)
					for name, value := range map[string]uint64{"pd": 1, "mkey_7_0": 0x45, "start_addr": 0x100000000, "len": 4096, "log_page_size": 12, "lr": 1, "lw": 1} {
						set(w[64:128], "mkc", name, value)
					}
					binary.BigEndian.PutUint64(w[128:], 0x90003)
					binary.BigEndian.PutUint32(mem.data[0x30084:], 3)
					ringOwnedSQ(t, m, 2, qpn)
					if m.cqs[2].producer != 1 || mem.data[0x4103f] != 0 || !m.keyAllows(key, 1, true) {
						t.Fatalf("UMR QPN=%#x: completions=%d consumer=%d colliding SQ=%t; memory registration did not complete", qpn, m.cqs[2].producer, m.objects[resourceKey{0x500, qpn}].consumer, m.objects[resourceKey{0x904, qpn}] != nil)
					}
					if got := binary.BigEndian.Uint32(mem.data[0x41038:0x4103c]) & 0xffffff; got != qpn {
						t.Fatalf("completion QPN=%#x, want %#x", got, qpn)
					}

					// A rejected UMR must also complete, allowing the driver to recover.
					w = mem.data[0x700c0:0x70140]
					w[3], w[11] = 0x25, 8
					binary.BigEndian.PutUint16(w[1:], 3)
					binary.BigEndian.PutUint32(w[4:], qpn<<8|8)
					binary.BigEndian.PutUint32(w[12:], 0xdead00)
					binary.BigEndian.PutUint32(mem.data[0x30084:], 5)
					ringOwnedSQ(t, m, 2, qpn)
					if m.cqs[2].producer != 2 || mem.data[0x4107f] != 0xd0 || mem.data[0x41077] != 2 {
						t.Fatal("invalid UMR did not deliver its error completion")
					}
					if m.cqs[1].producer != 0 || devx && m.cqs[3].producer != 0 {
						t.Fatal("UMR doorbell dispatched an ordinary send queue")
					}
				})
			}
		}
	}
}

func collisionUMRQP(t *testing.T, m *Model) uint32 {
	t.Helper()
	in := make([]byte, 280)
	c := in[24:256]
	c[1], c[10] = 12, 3<<3
	binary.BigEndian.PutUint32(c[12:16], 2)
	binary.BigEndian.PutUint32(c[124:128], 2)
	binary.BigEndian.PutUint32(c[156:160], 2)
	binary.BigEndian.PutUint64(c[160:168], 0x30080)
	binary.BigEndian.PutUint64(in[272:], 0x70000)
	id := mustCommand(t, m, 0x500, in)
	req := make([]byte, 272)
	binary.BigEndian.PutUint32(req[8:12], id)
	binary.BigEndian.PutUint32(req[28:32], 1)
	for _, op := range []uint16{0x502, 0x503, 0x504} {
		mustCommand(t, m, op, req)
	}
	return id
}

func collisionSQs(t *testing.T, m *Model, count int, devx bool) {
	t.Helper()
	var uid uint16
	in := make([]byte, 280)
	set(in[32:], "sqc", "cqn", 1)
	for name, value := range map[string]uint64{"pd": 1, "uar_page": 2, "wq_type": 1, "log_wq_stride": 6, "log_wq_sz": 2, "dbr_addr": 0x30010} {
		set(in[80:], "wq", name, value)
	}
	binary.BigEndian.PutUint64(in[272:], 0x50000)
	if devx {
		uid = steeringUID(t, m)
		pd := mustCommand(t, m, 0x800, steeringRequest(uid, 16))
		uar := mustCommand(t, m, 0x802, steeringRequest(uid, 16))
		cq := steeringRequest(uid, 280)
		for name, value := range map[string]uint64{"log_cq_size": 2, "uar_page": uint64(uar), "dbr_addr": 0x30040, "c_eqn_or_apu_element": get(m.cqs[1].context[:], "cqc", "c_eqn_or_apu_element")} {
			set(cq[16:80], "cqc", name, value)
		}
		binary.BigEndian.PutUint64(cq[272:], 0x42000)
		cqn := mustCommand(t, m, 0x400, cq)
		in = steeringRequest(uid, 272)
		in[32], in[33] = 0x10, 1
		set(in[32:], "sqc", "cqn", uint64(cqn))
		for name, value := range map[string]uint64{"pd": uint64(pd), "uar_page": uint64(uar), "wq_type": 1, "log_wq_stride": 6, "log_wq_sz": 2} {
			set(in[80:], "wq", name, value)
		}
		in[116] = 0xc0
		binary.BigEndian.PutUint32(in[120:], queueUMEM(t, m, uid, 0xa0001))
		binary.BigEndian.PutUint32(in[124:], queueUMEM(t, m, uid, 0xb0001))
	}
	// packetFixture already created the first ordinary SQ.
	for n := 1; n < count; n++ {
		id := mustCommand(t, m, 0x904, in)
		modify := steeringRequest(uid, 272)
		binary.BigEndian.PutUint32(modify[8:12], id)
		set(modify[32:], "sqc", "state", 1)
		mustCommand(t, m, 0x905, modify)
	}
}
