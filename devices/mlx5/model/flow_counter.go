// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import "encoding/binary"

const flowCounterLimit = 256
const flowCounterIDLimit = 512 // Includes alignment gaps; capacity remains 256.
const flowCounterBulk = 128

type flowCounter struct {
	packets, octets uint64
	base, count     uint32
}

func (m *Model) flowCounterCommand(op uint16, in, out []byte) error {
	size := 16
	if op == 0x93b {
		size = 32
	}
	if len(in) != size {
		out[0] = 0x50
		return nil
	}
	if len(out) < 16 {
		out[0] = 0x51
		return nil
	}
	if !m.initialized {
		out[0] = 4
		return nil
	}
	if !allZero(in[2:8]) {
		out[0] = 3
		return nil
	}
	if op == 0x939 {
		if !allZero(in[8:15]) || in[15] > 1 {
			out[0] = 3
			return nil
		}
		count := uint32(1)
		if in[15] == 1 {
			count = flowCounterBulk
		}
		if len(m.flowCounters)+int(count) > flowCounterLimit {
			out[0] = 0xf
			return nil
		}
		// Reserve ID zero, which represents no counter in flow entries.
		for base := count; base+count <= flowCounterIDLimit; base += count {
			free := true
			for id := base; id < base+count; id++ {
				if m.flowCounters[id] != nil {
					free = false
					break
				}
			}
			if !free {
				continue
			}
			for id := base; id < base+count; id++ {
				m.flowCounters[id] = &flowCounter{base: base, count: count}
			}
			binary.BigEndian.PutUint32(out[8:12], base)
			return nil
		}
		out[0] = 0xf
		return nil
	}
	id := binary.BigEndian.Uint32(in[8:12])
	if op == 0x93b {
		id = binary.BigEndian.Uint32(in[28:32])
	}
	counter := m.flowCounters[id]
	if op == 0x93a {
		if counter == nil || counter.base != id {
			out[0] = 5
			return nil
		}
		if !allZero(in[12:]) {
			out[0] = 3
			return nil
		}
		for _, table := range m.tables {
			for _, entry := range table.entries {
				if entry.counter >= id && entry.counter < id+counter.count {
					out[0] = 6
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
		out[0] = 3
		return nil
	}
	if count == 0 {
		if counter == nil {
			out[0] = 5
			return nil
		}
		count = 1
	} else if id%4 != 0 || id >= flowCounterIDLimit || count > flowCounterIDLimit-id {
		out[0] = 3
		return nil
	}
	if len(out) < 16+int(count)*16 {
		out[0] = 0x51
		return nil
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
