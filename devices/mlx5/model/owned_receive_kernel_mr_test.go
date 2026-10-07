// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestOwnedReceiveKernelRegisteredMR(t *testing.T) {
	m, mem, link, _, pd, _, _, rq, _ := ownedReceiveFixture(t)
	key := kernelCounterMR(t, m, pd) // Real kernel CREATE_MKEY followed by trusted UMR.
	postOwnedReceive(mem, key, 0x100000ffa)
	frame := ethernetFrame()
	link.rx = append(link.rx, frame)
	if err := m.HandleEvents(); err != nil {
		t.Fatal(err)
	}
	got := append(append([]byte{}, mem.data[0x60ffa:0x61000]...), mem.data[0x64000:0x64000+len(frame)-6]...)
	if mem.data[0x4003f] != 0x20 || !bytes.Equal(got, frame) || m.objects[resourceKey{0x908, rq}].consumer != 1 {
		t.Fatalf("kernel MTT receive failed: CQE=%x frame=%x", mem.data[0x40000:0x40040], got)
	}
	if !allZero(mem.data[0x61000:0x61040]) {
		t.Fatal("DMA assumed contiguous physical pages")
	}
}

func TestOwnedReceiveKernelMRProtection(t *testing.T) {
	for _, bad := range []string{"pa", "foreign_pd", "wrong_pd", "read_only", "stale", "range", "partial_page", "free", "tag", "missing_pages", "dead_uid"} {
		t.Run(bad, func(t *testing.T) {
			m, mem, link, uid, pd, _, _, rq, _ := ownedReceiveFixture(t)
			key := kernelCounterMR(t, m, pd)
			address := uint64(0x100000ffa)
			ctx := m.mkeys[key>>8]
			switch bad {
			case "pa":
				set(ctx, "mkc", "access_mode_1_0", 0)
			case "foreign_pd":
				m.resourceOwners[resourceKey{0x800, pd}] = uid + 1
			case "wrong_pd":
				set(ctx, "mkc", "pd", uint64(pd+1))
			case "read_only":
				set(ctx, "mkc", "lw", 0)
			case "stale":
				in := make([]byte, 16)
				binary.BigEndian.PutUint32(in[8:], key>>8)
				mustCommand(t, m, 0x202, in)
			case "range":
				address = 0x100001ff0
			case "partial_page":
				m.mkeyPages[key>>8][1] &^= 2
			case "free":
				set(ctx, "mkc", "free", 1)
			case "tag":
				key++
			case "missing_pages":
				delete(m.mkeyPages, key>>8)
			case "dead_uid":
				delete(m.userContexts, uid)
			}
			postOwnedReceive(mem, key, address)
			link.rx = append(link.rx, ethernetFrame())
			if err := m.HandleEvents(); err != nil {
				t.Fatal(err)
			}
			if !allZero(mem.data[0x60000:0x61000]) || !allZero(mem.data[0x64000:0x65000]) {
				t.Fatal("protection failure partially wrote packet")
			}
			if mem.data[0x4003f]>>4 != 0xe || mem.data[0x40037] != 4 || m.objects[resourceKey{0x908, rq}].consumer != 1 {
				t.Fatalf("missing terminal protection CQE: %x", mem.data[0x40000:0x40040])
			}
		})
	}
}
