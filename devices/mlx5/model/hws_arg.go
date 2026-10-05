// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import "encoding/binary"

const hwsARG = 0x23

// Live nv_hws reserves 512 slots before core allocation; 1024 keeps this
// bounded while allowing the observed 256-slot small-port request.
const hwsARGSlots = 1024

// OFED ifc.h modify_header_arg: 128 reserved bits then reserved8/access_pd24.
// Each argument index owns 64 bytes, written by GTA opmod1 (pat_arg.c).
// Pattern consumers retain this allocation until their STCs are released.
func (m *Model) argCommand(op, uid uint16, in, out []byte) error {
	id := binary.BigEndian.Uint32(in[8:12])
	if op == 0xa00 {
		if len(in) != 36 || id != 0 || in[12] > 10 || !allZero(in[13:33]) {
			m.resourceFailure(out, 3)
			return nil
		}
		pd := binary.BigEndian.Uint32(in[32:36])
		owner, ok := m.resourceOwners[resourceKey{0x800, pd}]
		if !ok || owner != uid {
			m.resourceFailure(out, 3)
			return nil
		}
		count := uint32(1) << in[12]
		used := uint32(0)
		for key := range m.hwsLeaves {
			if key.kind == hwsARG {
				used++
			}
		}
		if count > hwsARGSlots-used {
			m.resourceFailure(out, 0xf)
			return nil
		}
		for base := count; base <= 2*hwsARGSlots+1-count; base += count {
			free := true
			for n := uint32(0); n < count; n++ {
				if m.hwsLeaves[resourceKey{hwsARG, base + n}] != nil {
					free = false
					break
				}
			}
			if !free {
				continue
			}
			leaf := &hwsLeaf{owner: uid, count: count, argData: make([]byte, count*64)}
			copy(leaf.context[:20], in[16:])
			for n := uint32(0); n < count; n++ {
				m.hwsLeaves[resourceKey{hwsARG, base + n}] = leaf
			}
			binary.BigEndian.PutUint32(out[8:], base)
			return nil
		}
		m.resourceFailure(out, 0xf)
		return nil
	}
	leaf := m.hwsLeaves[resourceKey{hwsARG, id}]
	if leaf == nil {
		m.resourceFailure(out, 5)
		return nil
	}
	if leaf.owner != uid || id%leaf.count != 0 || len(in) != 16 || !allZero(in[12:]) {
		m.resourceFailure(out, 3)
		return nil
	}
	switch op {
	case 0xa03:
		if m.actionARGReferenced(id, leaf.count) {
			m.resourceFailure(out, 6)
			return nil
		}
		for n := uint32(0); n < leaf.count; n++ {
			delete(m.hwsLeaves, resourceKey{hwsARG, id + n})
		}
	default:
		m.resourceFailure(out, 2)
	}
	return nil
}

func (m *Model) prepareARG(sq *nicObject, w []byte) (func(), bool) {
	if len(w) != 128 || !allZero(w[16:64]) {
		return nil, false
	}
	id := binary.BigEndian.Uint32(w[12:16])
	leaf := m.hwsLeaves[resourceKey{hwsARG, id}]
	if leaf == nil || leaf.owner != sq.owner || binary.BigEndian.Uint32(leaf.context[16:20]) != get32(sq.context[48:], "wq", "pd") {
		return nil, false
	}
	offset := (id % leaf.count) * 64
	data := [64]byte{}
	copy(data[:], w[64:])
	return func() { copy(leaf.argData[offset:offset+64], data[:]) }, true
}
