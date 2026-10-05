// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import "encoding/binary"

const flowCounterLimit = 32768
const flowCounterIDLimit = 2 * flowCounterLimit // Bounded alignment gaps; capacity counts occupied slots.
const flowCounterBulk = 128
const flowCounterMaxLog = 15 // GENERAL_DEVICE_2 PD/log allocation; total capacity unchanged.

type flowCounter struct {
	owner           uint16
	pd              uint32
	packets, octets uint64
	base, count     uint32
}

func (m *Model) flowCounterCommand(op uint16, in, out []byte) error {
	size := 16
	if op == 0x93b {
		size = 32
	}
	if len(in) != size {
		m.resourceFailure(out, 0x50)
		return nil
	}
	if len(out) < 16 {
		m.resourceFailure(out, 0x51)
		return nil
	}
	if !m.initialized {
		m.resourceFailure(out, 4)
		return nil
	}
	uid, owned := m.steeringOwner(in)
	if !owned || !allZero(in[4:8]) {
		m.resourceFailure(out, 3)
		return nil
	}
	if op == 0x939 {
		pd := binary.BigEndian.Uint32(in[8:12])
		log := in[14]
		if pd > 0xffffff || !allZero(in[12:14]) || log > flowCounterMaxLog || in[15] > 1 || log != 0 && in[15] != 0 || pd != 0 && (!m.resources[resourceKey{0x800, pd}] || m.resourceOwners[resourceKey{0x800, pd}] != uid) {
			m.resourceFailure(out, 3)
			return nil
		}
		count := uint32(1) << log
		if in[15] == 1 {
			count = flowCounterBulk
		}
		// PD allocations reserve whole ASO groups, including holes. Legacy
		// counters may not occupy those holes and expose foreign group members.
		span := count
		if pd != 0 {
			span = max(span, 4)
		}
		occupied := len(m.flowCounters)
		var protected [][2]uint32
		for id, counter := range m.flowCounters {
			if id == counter.base && counter.pd != 0 {
				n := max(counter.count, 4)
				occupied += int(n - counter.count)
				protected = append(protected, [2]uint32{id, id + n})
			}
		}
		if occupied+int(span) > flowCounterLimit {
			m.resourceFailure(out, 0xf)
			return nil
		}
		// Reserve ID zero, which represents no counter in flow entries.
		for base := span; base+span <= flowCounterIDLimit; base += span {
			free := true
			for _, extent := range protected {
				if base < extent[1] && extent[0] < base+span {
					free = false
					break
				}
			}
			if !free {
				continue
			}
			for id := base; id < base+span; id++ {
				if m.flowCounters[id] != nil {
					free = false
					break
				}
			}
			if !free {
				continue
			}
			for id := base; id < base+count; id++ {
				m.flowCounters[id] = &flowCounter{owner: uid, pd: pd, base: base, count: count}
			}
			binary.BigEndian.PutUint32(out[8:12], base)
			return nil
		}
		m.resourceFailure(out, 0xf)
		return nil
	}
	id := binary.BigEndian.Uint32(in[8:12])
	if op == 0x93b {
		id = binary.BigEndian.Uint32(in[28:32])
	}
	counter := m.flowCounters[id]
	if op == 0x93a {
		if counter == nil || counter.base != id {
			m.resourceFailure(out, 5)
			return nil
		}
		if counter.owner != uid {
			m.resourceFailure(out, 3)
			return nil
		}
		if !allZero(in[12:]) {
			m.resourceFailure(out, 3)
			return nil
		}
		if m.stcReferences(0x14, id, counter.count) {
			m.resourceFailure(out, 6)
			return nil
		}
		for _, table := range m.tables {
			for _, entry := range table.entries {
				if entry.counter >= id && entry.counter < id+counter.count {
					m.resourceFailure(out, 6)
					return nil
				}
			}
		}
		for n := uint32(0); n < counter.count; n++ {
			delete(m.flowCounters, id+n)
		}
		return nil
	}
	count := uint32(binary.BigEndian.Uint16(in[26:28]))
	if !allZero(in[8:24]) || in[24]&0x7f != 0 || in[25] != 0 || count > flowCounterBulk {
		m.resourceFailure(out, 3)
		return nil
	}
	if count == 0 {
		if counter == nil {
			m.resourceFailure(out, 5)
			return nil
		}
		count = 1
	} else if id%4 != 0 || id >= flowCounterIDLimit || count > flowCounterIDLimit-id {
		m.resourceFailure(out, 3)
		return nil
	}
	if len(out) < 16+int(count)*16 {
		m.resourceFailure(out, 0x51)
		return nil
	}
	// Validate the whole range before returning or clearing any counters. A
	// sparse bulk read may include unallocated IDs, never a foreign owner.
	for n := uint32(0); n < count; n++ {
		if counter := m.flowCounters[id+n]; counter != nil && counter.owner != uid {
			m.resourceFailure(out, 3)
			return nil
		}
	}
	for n := uint32(0); n < count; n++ {
		offset := 16 + int(n)*16
		counter := m.flowCounters[id+n]
		if counter == nil {
			clear(out[offset : offset+16])
			continue
		}
		binary.BigEndian.PutUint64(out[offset:offset+8], counter.packets)
		binary.BigEndian.PutUint64(out[offset+8:offset+16], counter.octets)
		if in[24]&0x80 != 0 {
			counter.packets, counter.octets = 0, 0
		}
	}
	return nil
}
