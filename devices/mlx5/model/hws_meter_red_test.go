// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"encoding/binary"
	"os"
	"testing"
	"time"
)

func TestHWSMeterCapturedRedColorBlind(t *testing.T) {
	for _, pair := range []byte{0, 1} {
		for _, cqFault := range []bool{false, true} {
			f := newHWSMeterFixture(t, pair)
			w, err := os.ReadFile("testdata/meter-red-entry-68.bin")
			if err != nil {
				t.Fatal(err)
			}
			if len(w) != 128 || binary.BigEndian.Uint32(w[92:96]) != 0 {
				t.Fatal("captured RED input changed")
			}
			// Remap object identities and the fixture's match/action slots only.
			// Preserve the captured RED initial color in DW7.
			binary.BigEndian.PutUint16(w[1:], f.index)
			binary.BigEndian.PutUint32(w[4:], f.sq<<8|8)
			binary.BigEndian.PutUint32(w[12:], f.rtc)
			binary.BigEndian.PutUint32(w[20:], 3<<29)
			binary.BigEndian.PutUint32(w[24:], 6)
			binary.BigEndian.PutUint32(w[28:], 2)
			binary.BigEndian.PutUint32(w[32:], 5)
			binary.BigEndian.PutUint32(w[88:], 1)
			binary.BigEndian.PutUint32(w[92:], uint32(pair))
			tag := gtaWQE(f.sq, f.rtc, f.index, false, f.packet.frame)
			copy(w[96:], tag[96:])
			rtc := f.m.hwsLeaves[resourceKey{hwsRTC, f.rtc}]
			var original *hwsEntry
			for _, e := range rtc.entries {
				original = e
			}
			if original == nil {
				t.Fatal("missing original entry")
			}
			object := f.m.meters[f.meter+1]
			if object.data[int(pair)*32] != 0xa3 {
				t.Fatal("not an enabled color-blind profile")
			}
			if cqFault {
				binary.BigEndian.PutUint32(f.mem.data[0x30000:], f.m.cqs[1].producer)
				copy(f.mem.data[0x50000:], w)
				binary.BigEndian.PutUint32(f.mem.data[0x31004:], uint32(f.index+2))
				f.mem.failWrite = 0x400bf
				var db [8]byte
				binary.BigEndian.PutUint32(db[4:], f.sq<<8|1)
				if err := f.m.Write(uint64(f.uar)<<12|0x800, binary.LittleEndian.Uint64(db[:]), 8); err != nil {
					t.Fatal(err)
				}
				if err := f.m.HandleEvents(); err == nil {
					t.Fatal("CQ publication failure hidden")
				}
				for _, e := range rtc.entries {
					if e != original {
						t.Fatal("unpublished replacement committed")
					}
				}
				if !object.credit[pair].updated.IsZero() {
					t.Fatal("failed installation consumed credit")
				}
				f.mem.failWrite = ^uint64(0)
				resetGTAQueue(t, f.m, f.sq)
				// Reset restarts the SQ consumer: resubmit only the unpublished suffix.
				binary.BigEndian.PutUint16(w[1:], 0)
				userPostGTA(t, f.m, f.mem, f.uar, f.sq, w)
			} else {
				f.post(t, w)
			}
			if f.mem.data[0x400bf] == 0xd0 || f.m.cqs[1].producer != 3 {
				t.Fatalf("captured RED entry rejected: pair=%d cqFault=%v CQ=%x producer=%d", pair, cqFault, f.mem.data[0x400bf], f.m.cqs[1].producer)
			}
			for _, e := range rtc.entries {
				if e == original {
					t.Fatal("RED replacement not installed")
				}
			}
			if !object.credit[pair].updated.IsZero() {
				t.Fatal("installation consumed credit")
			}
			f.link.blocked = true
			f.forward(t)
			if !object.credit[pair].updated.IsZero() {
				t.Fatal("blocked destination consumed credit")
			}
			f.link.blocked = false
			now := time.Unix(100, 0)
			for i, want := range []uint32{2, 0} {
				hit, match, eval, lookupErr := f.m.evaluateFlow(f.m.fdbRoot, switchMatch(f.packet), f.packet.frame, now)
				if lookupErr != nil {
					t.Fatal(lookupErr)
				}
				if (hit != nil) != (i == 0) || binary.BigEndian.Uint32(match[216:220]) != 0xa5a5a500|want {
					t.Fatal("RED input must not override color-blind token result")
				}
				eval.commit()
			}
			if object.credit[pair].tokens != 0 || !object.credit[1-pair].updated.IsZero() {
				t.Fatal("meter pair credit isolation")
			}
		}
	}
}
