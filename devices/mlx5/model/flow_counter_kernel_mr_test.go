// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"encoding/binary"
	"testing"
)

func kernelCounterMR(t *testing.T, m *Model, pd uint32) uint32 {
	in := make([]byte, 272)
	for name, value := range map[string]uint64{"free": 1, "access_mode_1_0": 1, "umr_en": 1, "pd": uint64(pd), "qpn": 0xffffff, "mkey_7_0": 0x45, "log_page_size": 12, "translations_octword_size": 1} {
		set(in[16:80], "mkc", name, value)
	}
	id := mustCommand(t, m, 0x200, in)
	w := make([]byte, 144)
	binary.BigEndian.PutUint32(w[12:], id<<8|0x45)
	w[16] = 0xa0
	binary.BigEndian.PutUint16(w[20:], 1)
	binary.BigEndian.PutUint64(w[24:], 1<<29|1<<13|1<<7|1<<6|1<<1|1|1<<17|1<<18)
	for name, value := range map[string]uint64{"pd": uint64(pd), "mkey_7_0": 0x45, "start_addr": 0x100000000, "len": 8192, "log_page_size": 12, "lr": 1, "lw": 1} {
		set(w[64:128], "mkc", name, value)
	}
	binary.BigEndian.PutUint64(w[128:], 0x60003)
	binary.BigEndian.PutUint64(w[136:], 0x64003)
	// Existing trusted kernel registration-QP path. Counter execution below
	// must still enter through the owned SQ/MMIO/CQE path.
	ok, err := m.applyUMR(&nicObject{registrationOnly: true}, w)
	if err != nil {
		t.Fatal(err)
	}
	if !ok {
		t.Fatal("kernel registration")
	}
	return id<<8 | 0x45
}
func TestFlowCounterASOKernelRegisteredMR(t *testing.T) {
	m, mem, uid, uar, sq, _, id, _ := counterASOFixture(t)
	pd := m.flowCounters[id].pd
	key := kernelCounterMR(t, m, pd)
	m.flowCounters[id].packets = 123
	m.flowCounters[id].octets = 456
	w := counterASOWQE(sq, id, key, 0)
	clear(w[56:64])
	userPostGTA(t, m, mem, uar, sq, w)
	got := append(append([]byte{}, mem.data[0x60ffa:0x61000]...), mem.data[0x64000:0x6403a]...)
	if binary.BigEndian.Uint64(got) != 123 || binary.BigEndian.Uint64(got[8:]) != 456 || mem.data[0x4003f] != 0 {
		t.Fatal("kernel registered MR ASO failed")
	}
	// A trusted key is insufficient: the receiving PD must still belong to UID.
	m.resourceOwners[resourceKey{0x800, pd}] = uid + 1
	w = counterASOWQE(sq, id, key, 2)
	userPostGTA(t, m, mem, uar, sq, w)
	if mem.data[0x4007f] != 0xd0 {
		t.Fatal("foreign PD authority accepted")
	}
}
func TestFlowCounterASOKernelMRProtection(t *testing.T) {
	for _, bad := range []string{"pa", "free", "stale", "wrong_pd", "read_only", "page_permission", "extent", "tag"} {
		t.Run(bad, func(t *testing.T) {
			m, mem, _, uar, sq, _, id, _ := counterASOFixture(t)
			key := kernelCounterMR(t, m, m.flowCounters[id].pd)
			ctx := m.mkeys[key>>8]
			switch bad {
			case "pa":
				set(ctx, "mkc", "access_mode_1_0", 0)
			case "free":
				set(ctx, "mkc", "free", 1)
			case "stale":
				in := make([]byte, 16)
				binary.BigEndian.PutUint32(in[8:], key>>8)
				mustCommand(t, m, 0x202, in)
			case "wrong_pd":
				set(ctx, "mkc", "pd", 999)
			case "read_only":
				set(ctx, "mkc", "lw", 0)
			case "page_permission":
				m.mkeyPages[key>>8][1] &^= 2
			case "extent":
				set(ctx, "mkc", "len", 4096)
			case "tag":
				key++
			}
			userPostGTA(t, m, mem, uar, sq, counterASOWQE(sq, id, key, 0))
			if !allZero(mem.data[0x60ffa:0x61000]) || !allZero(mem.data[0x64000:0x6403a]) || mem.data[0x4003f] != 0xd0 {
				t.Fatal("invalid kernel MR accepted")
			}
		})
	}
}
