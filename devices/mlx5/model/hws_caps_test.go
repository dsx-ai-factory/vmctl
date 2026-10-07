// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestHWSCapabilityQueries(t *testing.T) {
	m, _ := sfManager(t)
	uid := steeringUID(t, m)
	for _, group := range []uint16{0x20, 0x1b} {
		var first []byte
		for _, owner := range []uint16{0, uid} {
			for _, mode := range []uint16{0, 1} {
				in := steeringRequest(owner, 16)
				binary.BigEndian.PutUint16(in[6:], group<<1|mode)
				out := ownerStatus(t, m, 0x100, in, 4112, 0)
				want := make([]byte, 4112)
				if group == 0x20 {
					want[36] = 50 // payload bit0xa0: bounded header insertion byte limit.
					want[90] = 15
				} // payload bit0x253: five-bit counter log max.
				if group == 0x1b {
					// Source wire offsets, independent of the production field map.
					copy(want[16:], []byte{19, 13, 8, 0, 0x80, 10, 0, 16, 0, 2, 3, 7, 0, 0, 0, 0x10})
					want[47] = 0x80 // STC action0x87 capability bit71.
					want[72] = 0x20 // fdb_unified_en at payloadbit0x1c2
				}
				if !bytes.Equal(out, want) {
					t.Fatalf("group %x owner %d mode %d unexpected wire response", group, owner, mode)
				}
				if first == nil {
					first = out
				} else if !bytes.Equal(first, out) {
					t.Fatal("current/max or UID changed function capability")
				}
			}
		}
	}
	general := firmware(t, m, 0x100, make([]byte, 16), 4112)
	if get(general[16:], "cmd_hca_cap", "hca_cap_2") != 1 {
		t.Fatal("general-device-2 query not advertised")
	}
	if get(general[16:], "cmd_hca_cap", "wqe_based_flow_table_update_cap") != 1 || get(general[16:], "cmd_hca_cap", "match_definer_format_supported") != uint64(1)<<61 {
		t.Fatal("experimental HWS capability mismatch")
	}
}

func TestHWSCapabilityAuthorityAndMalformed(t *testing.T) {
	m, _ := sfManager(t)
	uid := steeringUID(t, m)
	for _, group := range []uint16{0x20, 0x1b} {
		for _, owner := range []uint16{0, uid} {
			in := steeringRequest(owner, 16)
			binary.BigEndian.PutUint16(in[6:], group<<1|1)
			for _, at := range []int{4, 5, 8, 9, 10, 11, 12, 13, 14, 15} {
				bad := bytes.Clone(in)
				bad[at] = 1
				ownerStatus(t, m, 0x100, bad, 4112, 3)
			}
			ownerStatus(t, m, 0x100, append(bytes.Clone(in), 0), 4112, 3)
			ownerStatus(t, m, 0x100, in, 4111, 0x51)
		}
		bad := steeringRequest(0xfffe, 16)
		binary.BigEndian.PutUint16(bad[6:], group<<1|1)
		ownerStatus(t, m, 0x100, bad, 4112, 3)
	}
	m.enabled = false
	in := steeringRequest(0, 16)
	binary.BigEndian.PutUint16(in[6:], 0x41)
	ownerStatus(t, m, 0x100, in, 4112, 4)
	plain, _ := newTestModel(t)
	mustCommand(t, plain, opEnableHCA, make([]byte, 16))
	ownerStatus(t, plain, 0x100, in, 4112, 0)
	binary.BigEndian.PutUint16(in[6:], 0x37)
	ownerStatus(t, plain, 0x100, in, 4112, 2)
}

func TestHWSCapabilityLimitsMatchAllocations(t *testing.T) {
	m, _, _, uid, _, _, rtc, _, _, _ := userEntryFixture(t)
	for _, kind := range []uint16{hwsSTC, hwsSTE} {
		in := hwsRequest(uid, kind, 0, 144)
		in[12], in[33] = 7, 0xb
		mustCommand(t, m, 0xa00, in)
		in[12] = 11
		if kind == hwsSTE {
			in[12] = 17
		}
		ownerStatus(t, m, 0xa00, in, 16, 3)
	}
	original := m.hwsLeaves[resourceKey{hwsRTC, rtc}]
	in := hwsRequest(uid, hwsRTC, 0, 144)
	copy(in[16:], original.context[:])
	// One RTC exists already. The advertised 2^8 aggregate limit is real,
	// independent of free space or caller UID, rather than a fabricated maximum.
	for i := 1; i < 256; i++ {
		mustCommand(t, m, 0xa00, in)
	}
	ownerStatus(t, m, 0xa00, in, 16, 0xf)
	query := steeringRequest(uid, 16)
	binary.BigEndian.PutUint16(query[6:], 0x37)
	out := ownerStatus(t, m, 0x100, query, 4112, 0)
	if out[18] != 8 {
		t.Fatal("capability changed with free allocation count")
	}
	for _, group := range []uint16{7, 8} {
		binary.BigEndian.PutUint16(query[6:], group<<1|1)
		caps := ownerStatus(t, m, 0x100, query, 4112, 0)
		var properties []byte
		if group == 7 {
			properties = section(caps[16:], "flow_table_nic_cap", "flow_table_properties_nic_receive")
		} else {
			properties = caps[80:144]
		}
		if get(properties, "flow_table_prop_layout", "reparse") != 1 {
			t.Fatal("experimental live reparse gate missing")
		}
	}
}
