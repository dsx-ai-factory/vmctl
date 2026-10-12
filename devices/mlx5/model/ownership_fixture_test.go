// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/binary"
	"github.com/nvidia-dev/vmctl/devices/mlx5/internal/statistics"
)

// A bounded output sink isolates model work from socket scheduling and TLS.
// Count and inspect deliveries so a silent drop cannot benchmark as success.
type benchSwitchSink struct {
	packets uint64
	bytes   uint64
	last    byte
}

func (s *benchSwitchSink) TryReceive() ([]byte, bool) { return nil, false }
func (s *benchSwitchSink) TryTransmit(p []byte) bool {
	s.packets++
	s.bytes += uint64(len(p))
	s.last = p[len(p)-1]
	return true
}

func benchSwitchFixture(rules, depth int, host, reparse bool) (*Model, switchPacket, *benchSwitchSink) {
	frame := make([]byte, 1514)
	copy(frame[:12], []byte{2, 0, 0, 0, 0, 2, 2, 0, 0, 0, 0, 1})
	binary.BigEndian.PutUint16(frame[12:], 0x800)
	frame[14] = 0x45
	binary.BigEndian.PutUint16(frame[16:], 1500)
	frame[22] = 64
	frame[23] = 6
	copy(frame[26:34], []byte{198, 18, 77, 1, 198, 18, 77, 2})
	binary.BigEndian.PutUint16(frame[34:], 45599)
	binary.BigEndian.PutUint16(frame[36:], 5202)
	frame[46] = 0x50
	frame[47] = 0x18
	sink := &benchSwitchSink{}
	m := &Model{tables: map[uint32]*flowTable{}, fdbRoot: 1, embedded: true, initialized: true, link: sink}
	m.port.admin = 1
	m.port.vportAdmin = 1
	m.port.eswAdmin = 1
	m.SetStatistics(&statistics.Collection{})
	packet := switchPacket{source: 5, frame: frame}
	destination := uint32(0xffff)
	if host {
		packet.source = 0xffff
		destination = 5
		m.hostFunctions = &hostFunctions{total: 16, count: 16, gate: true}
		port := &Model{enabled: true}
		port.port.vportAdmin = 1
		m.hostFunctions.ports[5] = port
		m.hostFunctions.links[5] = sink
	}
	match := switchMatch(packet)
	for table := 1; table <= depth; table++ {
		mask := make([]byte, 512)
		binary.BigEndian.PutUint16(mask[70:], 0xffff)
		entries := map[uint32]*flowEntry{}
		indices := make([]uint32, rules)
		for i := 0; i < rules; i++ {
			value := make([]byte, 512)
			copy(value, match[:])
			binary.BigEndian.PutUint16(value[70:], uint16(100+i))
			e := &flowEntry{group: 0, value: value, action: 4, destination: destination, reparse: reparse}
			if table < depth {
				e.kind = 1
				e.destination = uint32(table + 1)
			}
			if i == rules-1 {
				copy(value, match[:])
			}
			entries[uint32(i)] = e
			indices[i] = uint32(i)
		}
		m.tables[uint32(table)] = &flowTable{kind: 4, context: make([]byte, 40), groups: map[uint32]*flowGroup{0: benchFlowGroup(mask)}, entries: entries, indices: indices}
	}
	return m, packet, sink
}
