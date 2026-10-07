// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"bytes"
	"encoding/binary"
	"os"
	"testing"
)

func TestHWSSmallFenceARGOrdering(t *testing.T) {
	for _, mode := range []string{"captured", "ARGcqFailure", "entryCQFailure", "invalidPredecessor"} {
		t.Run(mode, func(t *testing.T) {
			m, mem, link, uid, uar, sq, rtc, target, root, group := userEntryFixture(t)
			pd := get32(m.objects[resourceKey{0x904, sq}].context[48:], "wq", "pd")
			arg := mustCommand(t, m, 0xa00, argRequest(uid, pd, 5))
			leaf := m.hwsLeaves[resourceKey{hwsARG, arg}]
			// Use one existing IPv4 SET pattern so the captured ARG data has an
			// observable packet effect, in addition to checking commit order below.
			patIn := hwsRequest(uid, hwsPattern, 0, 56)
			patIn[32] = 1
			copy(patIn[48:], []byte{0x10, 0x15, 0, 0, 0, 0, 0, 0})
			pat := mustCommand(t, m, 0xa00, patIn)
			sid := binary.BigEndian.Uint32(m.hwsLeaves[resourceKey{hwsRTC, rtc}].context[32:])
			st := stcModify(uid, sid, 5, 0x0e, 6, pat)
			binary.BigEndian.PutUint32(st[52:], arg)
			mustCommand(t, m, 0xa01, st)
			mustCommand(t, m, 0x936, entryJump(0, root, group, target))
			aw, err := os.ReadFile("testdata/small-fence-arg-65.bin")
			if err != nil {
				t.Fatal(err)
			}
			ew, err := os.ReadFile("testdata/small-fence-entry-65.bin")
			if err != nil {
				t.Fatal(err)
			}
			binary.BigEndian.PutUint16(aw[1:], 0)
			binary.BigEndian.PutUint32(aw[4:], sq<<8|8)
			binary.BigEndian.PutUint32(aw[12:], arg+16)
			binary.BigEndian.PutUint16(ew[1:], 2)
			binary.BigEndian.PutUint32(ew[4:], sq<<8|8)
			binary.BigEndian.PutUint32(ew[12:], rtc)
			binary.BigEndian.PutUint32(ew[20:], 3<<29)
			binary.BigEndian.PutUint32(ew[24:], 1)
			binary.BigEndian.PutUint32(ew[28:], 2)
			binary.BigEndian.PutUint32(ew[32:], 5)
			if ew[11] != 0x28 || binary.BigEndian.Uint32(ew[92:]) != 16 {
				t.Fatal("captured fence/ARG offset changed")
			}
			if mode == "ARGcqFailure" {
				aw[11] = 8
				mem.failWrite = 0x4003f
			}
			if mode == "entryCQFailure" {
				mem.failWrite = 0x4003f
			}
			if mode == "invalidPredecessor" {
				aw[16] = 1
			}
			copy(mem.data[0x50000:], aw)
			copy(mem.data[0x50080:], ew)
			binary.BigEndian.PutUint32(mem.data[0x31004:], 4)
			ring := func() {
				t.Helper()
				var db [8]byte
				binary.BigEndian.PutUint32(db[4:], sq<<8|1)
				if err := m.Write(uint64(uar)<<12|0x800, binary.LittleEndian.Uint64(db[:]), 8); err != nil {
					t.Fatal(err)
				}
			}
			ring()
			err = m.HandleEvents()
			entries := m.hwsLeaves[resourceKey{hwsRTC, rtc}]
			if mode == "invalidPredecessor" {
				if err != nil {
					t.Fatal(err)
				}
				if len(entries.entries) != 0 || !allZero(leaf.argData) || get(m.objects[resourceKey{0x904, sq}].context, "sqc", "state") != 3 {
					t.Fatal("invalid ARG did not block fenced entry")
				}
				return
			}
			if mode == "ARGcqFailure" || mode == "entryCQFailure" {
				if err == nil || len(entries.entries) != 0 {
					t.Fatal("CQ failure installed entry or hid error")
				}
				wantConsumer := uint32(0)
				if mode == "entryCQFailure" {
					wantConsumer = 2
				}
				if m.objects[resourceKey{0x904, sq}].consumer != wantConsumer {
					t.Fatal("CQ fault advanced wrong WQE")
				}
				if mode == "ARGcqFailure" && (!allZero(leaf.argData)) {
					t.Fatal("failed ARG published or successor ran")
				}
				mem.failWrite = ^uint64(0)
				// Existing asynchronous DMA errors put the SQ in ERROR.
				// Recovery resets its consumer; resubmit only the uncommitted
				// suffix, never the already committed unsignalled ARG write.
				resetGTAQueue(t, m, sq)
				if mode == "entryCQFailure" {
					binary.BigEndian.PutUint16(ew[1:], 0)
					copy(mem.data[0x50000:], ew)
					binary.BigEndian.PutUint32(mem.data[0x31004:], 2)
				}
				ring()
				if err := m.HandleEvents(); err != nil {
					t.Fatal(err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			wantFinal := uint32(4)
			if mode == "entryCQFailure" {
				wantFinal = 2
			}
			if len(entries.entries) != 1 || m.objects[resourceKey{0x904, sq}].consumer != wantFinal {
				t.Fatalf("fenced pair not committed entries=%d consumer=%d state=%d", len(entries.entries), m.objects[resourceKey{0x904, sq}].consumer, get(m.objects[resourceKey{0x904, sq}].context, "sqc", "state"))
			}
			if !bytes.Equal(leaf.argData[16*64:17*64], aw[64:]) {
				t.Fatal("committed ARG contents changed across entry retry")
			}
			frame := patternUDP(t)
			if _, err := m.forwardSwitch(switchPacket{frame: frame}); err != nil {
				t.Fatal(err)
			}
			if len(link.tx) != 1 || binary.BigEndian.Uint32(link.tx[0][26:]) != 0x00040800 || patternReviewChecksum(link.tx[0][14:34]) != 0 || patternReviewTransport(link.tx[0]) != 0 {
				t.Fatal("fenced ARG contents not executed")
			}
		})
	}
}
func TestHWSSmallFenceReservedModes(t *testing.T) {
	for _, flags := range []byte{0x18, 0x48, 0x68, 0x88, 0xa8, 0xc8, 0xe8} {
		m, mem, _, _, uar, sq, rtc, _, _, _ := userEntryFixture(t)
		w := gtaWQE(sq, rtc, 0, false, ethernetFrame())
		w[11] = flags
		userPostGTA(t, m, mem, uar, sq, w)
		if len(m.hwsLeaves[resourceKey{hwsRTC, rtc}].entries) != 0 || mem.data[0x4003f]>>4 != 0xd {
			t.Fatalf("unsupported fence flags%x accepted", flags)
		}
	}
	// Small-fence acceptance is limited to GTA entries, not ARG writes.
	m, mem, uid, uar, _, sq, _ := devxQueueFixture(t)
	pd := get32(m.objects[resourceKey{0x904, sq}].context[48:], "wq", "pd")
	arg := mustCommand(t, m, 0xa00, argRequest(uid, pd, 0))
	w := argWQE(sq, arg, 0, 0x77)
	w[11] = 0x28
	userPostGTA(t, m, mem, uar, sq, w)
	if !allZero(m.hwsLeaves[resourceKey{hwsARG, arg}].argData) || mem.data[0x4003f]>>4 != 0xd {
		t.Fatal("small fence broadened to ARG opcode")
	}
}
