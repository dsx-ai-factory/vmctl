// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/binary"
	"testing"
)

func stcVport(uid uint16, id uint32, action byte, owner, port uint16, explicit bool) []byte {
	in := stcModify(uid, id, 0, action, 3, 0)
	binary.BigEndian.PutUint16(in[48:], owner)
	binary.BigEndian.PutUint16(in[50:], port)
	if explicit {
		in[52] = 0x80
	}
	return in
}
func TestHWSSTCLocalVportDestinations(t *testing.T) {
	_, m, _, _ := hostFunctionPair(t)
	m.enabled, m.initialized = true, true
	uid := steeringUID(t, m)
	local := uint16(get(m.caps[:], "cmd_hca_cap", "vhca_id"))
	mustCommand(t, m, opAllocSF, sfRequest(SFBaseID, 16))
	for _, direction := range []byte{0xa, 0xb, 0xc} {
		in := hwsRequest(uid, 0x40, 0, 144)
		in[33] = direction
		id := mustCommand(t, m, 0xa00, in)
		for _, port := range []uint16{m.managerVport(), 0, 1, SFBaseID} {
			for _, explicit := range []bool{false, true} {
				request := stcVport(uid, id, 0x85, local, port, explicit)
				mustCommand(t, m, 0xa01, request)
				out := ownerStatus(t, m, 0xa02, hwsRequest(uid, 0x40, id, 16), 144, 0)
				if out[35] != 0x85 || binary.BigEndian.Uint16(out[50:52]) != port || out[33] != direction || out[52] != request[52] {
					t.Fatal("destination identity changed")
				}
			}
		}
		ownerStatus(t, m, opDeallocSF, sfRequest(SFBaseID, 16), 16, 6)
		// The wire action for uplink uses vport zero, distinct from host PF zero.
		for _, wire := range []uint16{0, 0xffff} {
			for _, explicit := range []bool{false, true} {
				mustCommand(t, m, 0xa01, stcVport(uid, id, 0x86, local, wire, explicit))
			}
		}
		out := ownerStatus(t, m, 0xa02, hwsRequest(uid, 0x40, id, 16), 144, 0)
		if out[35] != 0x86 {
			t.Fatal("uplink changed to host PF")
		}
	}
	ownerStatus(t, m, opDeallocSF, sfRequest(SFBaseID, 16), 16, 0)
}

func TestHWSSTCDestinationRejectsForeignAndInvalidTargets(t *testing.T) {
	_, m, _, _ := hostFunctionPair(t)
	m.enabled, m.initialized = true, true
	uid, other := steeringUID(t, m), steeringUID(t, m)
	local := uint16(get(m.caps[:], "cmd_hca_cap", "vhca_id"))
	mustCommand(t, m, opAllocSF, sfRequest(SFBaseID, 16))
	in := hwsRequest(uid, 0x40, 0, 144)
	in[33] = 0xa
	id := mustCommand(t, m, 0xa00, in)
	original := stcVport(uid, id, 0x85, local, SFBaseID, false)
	mustCommand(t, m, 0xa01, original)
	for _, request := range [][]byte{
		stcVport(uid, id, 0x85, local+1, SFBaseID, true),
		stcVport(uid, id, 0x85, local+1, SFBaseID, false),
		stcVport(uid, id, 0x85, 0, SFBaseID, true),
		stcVport(uid, id, 0x85, local, 0xffff, false),
		stcVport(uid, id, 0x85, local, SFBaseID+1, false),
		stcVport(uid, id, 0x85, local, 0xfffd, false),
		stcVport(uid, id, 0x86, local, 1, false),
		stcVport(uid, id, 0x86, local+1, 0xffff, false),
		stcVport(uid, id, 0x86, local+1, 0xffff, true),
		stcVport(uid, id, 0x86, local, m.managerVport(), false),
		stcVport(other, id, 0x85, local, 0, false),
		stcVport(0, id, 0x85, local, 0, false),
	} {
		ownerStatus(t, m, 0xa01, request, 16, 3)
	}
	for _, at := range []int{52, 53, 54, 63} {
		bad := append([]byte(nil), original...)
		bad[at] = 1
		ownerStatus(t, m, 0xa01, bad, 16, 3)
	}
	bad := append([]byte(nil), original...)
	bad[34] = 0
	ownerStatus(t, m, 0xa01, bad, 16, 3)
	// Failed replacements must retain the SF reference and original descriptor.
	ownerStatus(t, m, opDeallocSF, sfRequest(SFBaseID, 16), 16, 6)
	out := ownerStatus(t, m, 0xa02, hwsRequest(uid, 0x40, id, 16), 144, 0)
	if binary.BigEndian.Uint16(out[50:52]) != SFBaseID {
		t.Fatal("failed modify changed target")
	}
	ownerStatus(t, m, 0xa03, hwsRequest(uid, 0x40, id, 16), 16, 0)
	ownerStatus(t, m, opDeallocSF, sfRequest(SFBaseID, 16), 16, 0)
	id = mustCommand(t, m, 0xa00, in)
	ownerStatus(t, m, 0xa01, stcVport(uid, id, 0x85, local, SFBaseID, false), 16, 3)
	// Unspecified local owner is valid; an explicit remote-owner selector is not.
	mustCommand(t, m, 0xa01, stcVport(uid, id, 0x85, 0, m.managerVport(), false))
	m.switchID = 0
	ownerStatus(t, m, 0xa01, stcVport(uid, id, 0x85, local, 0, false), 16, 3)
}

func TestHWSSTCNonEmbeddedManagerIdentity(t *testing.T) {
	m, _ := sfManager(t)
	uid := steeringUID(t, m)
	in := hwsRequest(uid, 0x40, 0, 144)
	in[33] = 0xb
	id := mustCommand(t, m, 0xa00, in)
	local := uint16(get(m.caps[:], "cmd_hca_cap", "vhca_id"))
	if m.managerVport() != 0 {
		t.Fatal("test expects nonembedded manager")
	}
	mustCommand(t, m, 0xa01, stcVport(uid, id, 0x85, local, 0, false))
	ownerStatus(t, m, 0xa01, stcVport(uid, id, 0x85, local, 0xfffe, false), 16, 3)
	ownerStatus(t, m, 0xa01, stcVport(uid, id, 0x85, local, 1, false), 16, 3)
	mustCommand(t, m, 0xa01, stcVport(uid, id, 0x86, local, 0, true))
}
