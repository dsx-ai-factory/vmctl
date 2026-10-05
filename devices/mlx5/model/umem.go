// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import "encoding/binary"

// Each registration retains at most 4096 PTEs; this shared per-device limit
// bounds retained page-list storage to 8 MiB across all user contexts.
const userMemoryLimit = 256

// userMemory retains the driver's pinned guest page list. Registration alone
// grants no access: queue creation must validate the owner and requested extent.
type userMemory struct {
	owner     uint16
	pageShift uint
	offset    uint32
	pages     []uint64
}

func (m *Model) userMemoryCommand(op uint16, in, out []byte) error {
	if len(out) < 16 {
		m.resourceFailure(out, 0x51)
		return nil
	}
	if !m.initialized {
		m.resourceFailure(out, 4)
		return nil
	}
	uid := binary.BigEndian.Uint16(in[2:4])
	if uid == 0 || !m.userContexts[uid] {
		m.resourceFailure(out, 3)
		return nil
	}
	if op == 0xa0a {
		if len(in) != 16 || !allZero(in[4:8]) || in[8] != 0 || !allZero(in[12:]) {
			m.resourceFailure(out, 3)
			return nil
		}
		id := binary.BigEndian.Uint32(in[8:12])
		memory := m.userMemory[id]
		if memory == nil || memory.owner != uid {
			m.resourceFailure(out, 5)
			return nil
		}
		for _, obj := range m.objects {
			if obj.nonWire && (obj.queueMemory == id || obj.doorbellMemory == id) {
				m.resourceFailure(out, 6)
				return nil
			}
		}
		for _, key := range m.registeredKeys {
			if key.memory == id {
				m.resourceFailure(out, 6)
				return nil
			}
		}
		for _, cq := range m.cqs {
			if cq.umem == id || cq.doorbellUMEM == id {
				m.resourceFailure(out, 6)
				return nil
			}
		}
		for _, obj := range m.objects {
			if obj.umem == id || obj.doorbellUMEM == id {
				m.resourceFailure(out, 6)
				return nil
			}
		}
		delete(m.userMemory, id)
		return nil
	}
	if len(in) < 56 {
		m.resourceFailure(out, 0x50)
		return nil
	}
	// The fixed header is 16 bytes followed by a 32-byte UMEM context.
	// ATS and all reserved fields are unsupported. MTT entries retain R/W bits.
	count := binary.BigEndian.Uint64(in[40:48])
	shift := uint(in[35]) + 12
	offset := binary.BigEndian.Uint32(in[36:40])
	if !allZero(in[4:35]) || in[35] > 18 || count == 0 || count > 4096 ||
		uint64(len(in))-48 != count*8 || uint64(offset) >= uint64(1)<<shift {
		m.resourceFailure(out, 3)
		return nil
	}
	pages := make([]uint64, count)
	for i := range pages {
		page := binary.BigEndian.Uint64(in[48+i*8 : 56+i*8])
		base := page &^ uint64(3)
		if page&3 == 0 || base&((uint64(1)<<shift)-1) != 0 || base > ^uint64(0)-(uint64(1)<<shift) {
			m.resourceFailure(out, 3)
			return nil
		}
		pages[i] = page
	}
	for id := uint32(1); id <= userMemoryLimit; id++ {
		if m.userMemory[id] == nil {
			m.userMemory[id] = &userMemory{owner: uid, pageShift: shift, offset: offset, pages: pages}
			binary.BigEndian.PutUint32(out[8:12], id)
			return nil
		}
	}
	m.resourceFailure(out, 0xf)
	return nil
}

// userRing resolves an owned UMEM extent into the same guest-physical ring used
// by kernel queues. Permissions are checked before any DMA can be performed.
func (m *Model) userRing(uid uint16, id uint32, offset uint64, logSize, logStride uint, access uint64) (dmaRing, bool) {
	memory := m.userMemory[id]
	if memory == nil || memory.owner != uid || logSize > 15 || logStride > 8 || logSize+logStride > 24 {
		return dmaRing{}, false
	}
	size := uint64(1) << (logSize + logStride)
	capacity := uint64(len(memory.pages)) << memory.pageShift
	if offset > capacity || uint64(memory.offset) > capacity-offset {
		return dmaRing{}, false
	}
	start := offset + uint64(memory.offset)
	if size > capacity-start {
		return dmaRing{}, false
	}
	first, last := start>>memory.pageShift, (start+size-1)>>memory.pageShift
	r := dmaRing{pageShift: memory.pageShift, logSize: logSize, logStride: logStride, baseOffset: start & ((uint64(1) << memory.pageShift) - 1)}
	for _, page := range memory.pages[first : last+1] {
		if page&access != access {
			return dmaRing{}, false
		}
		r.pages = append(r.pages, page&^uint64(3))
	}
	return r, true
}
