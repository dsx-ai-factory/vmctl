// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import "encoding/binary"

// queryEthernetPKeys exposes the default partition identity that the verbs core
// queries even for raw Ethernet. It does not enable InfiniBand or RDMA traffic.
// pkey_table_size=0 encodes 128 entries; Ethernet uses only entry zero.
func (m *Model) queryEthernetPKeys(in, out []byte) error {
	if len(in) != 16 {
		m.resourceFailure(out, 0x50)
		return nil
	}
	if len(out) < 20 {
		m.resourceFailure(out, 0x51)
		return nil
	}
	if !m.initialized {
		m.resourceFailure(out, 4)
		return nil
	}
	if !allZero(in[2:9]) || in[9] > 1 || !allZero(in[10:14]) {
		m.resourceFailure(out, 3)
		return nil
	}
	index := binary.BigEndian.Uint16(in[14:16])
	if index != 0xffff && index >= 128 {
		m.resourceFailure(out, 3)
		return nil
	}
	if index == 0xffff && len(out) < 16+128*4 {
		m.resourceFailure(out, 0x51)
		return nil
	}
	clear(out[16:])
	if index == 0 || index == 0xffff {
		binary.BigEndian.PutUint16(out[18:20], 0xffff)
	}
	return nil
}

// userContextCommand implements the bounded ownership context used by DEVX.
// Capability flags remain zero; dispatch permits only implemented owned objects.
func (m *Model) userContextCommand(op uint16, in, out []byte) error {
	size := 16
	if op == 0xa04 {
		size = 64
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
	if !allZero(in[2:10]) || !allZero(in[12:]) {
		m.resourceFailure(out, 3)
		return nil
	}
	uid := binary.BigEndian.Uint16(in[10:12])
	if op == 0xa06 {
		if uid == 0 || !m.userContexts[uid] {
			m.resourceFailure(out, 5)
			return nil
		}
		for _, life := range m.resourceLife {
			if life.retired && life.owner == uid {
				m.resourceFailure(out, 6)
				return nil
			}
		}
		for _, owner := range m.resourceOwners {
			if owner == uid {
				m.resourceFailure(out, 6)
				return nil
			}
		}
		for _, object := range m.objects {
			if object.owner == uid {
				m.resourceFailure(out, 6)
				return nil
			}
		}
		for _, memory := range m.userMemory {
			if memory.owner == uid {
				m.resourceFailure(out, 6)
				return nil
			}
		}
		for _, table := range m.tables {
			if table.owner == uid {
				m.resourceFailure(out, 6)
				return nil
			}
		}
		for _, header := range m.modifyHeaders {
			if header.owner == uid {
				m.resourceFailure(out, 6)
				return nil
			}
		}
		for _, meter := range m.meters {
			if meter.owner == uid {
				m.resourceFailure(out, 6)
				return nil
			}
		}
		for _, counter := range m.flowCounters {
			if counter.owner == uid {
				m.resourceFailure(out, 6)
				return nil
			}
		}
		for _, leaf := range m.hwsLeaves {
			if leaf.owner == uid {
				m.resourceFailure(out, 6)
				return nil
			}
		}
		for _, cq := range m.cqs {
			if cq.owner == uid {
				m.resourceFailure(out, 6)
				return nil
			}
		}
		delete(m.userContexts, uid)
		return nil
	}
	if uid != 0 {
		m.resourceFailure(out, 3)
		return nil
	}
	for id := uint16(1); id < 64; id++ {
		if !m.userContexts[id] {
			m.userContexts[id] = true
			binary.BigEndian.PutUint16(out[10:12], id)
			return nil
		}
	}
	m.resourceFailure(out, 0xf)
	return nil
}
