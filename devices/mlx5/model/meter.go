// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/binary"
	"sync"
	"time"
)

const meterObjectType = 0x24
const meterObjectMaxLog = 13
const meterObjectLimit = 1 << meterObjectMaxLog

// Each ASO object contains two independent meters. The command namespace and
// protection domain belong to this function, just like its queues and mkeys.
type meterObject struct {
	// mu protects both parameter slots and their credits. Resource lookup and
	// lifetime still require the native PF-family callback guard.
	mu              sync.Mutex
	owner           uint16
	base, count, pd uint32
	credit          [2]meterCredit
	data            [64]byte
}

func (m *Model) meterCommand(op uint16, in, out []byte) error {
	if len(in) < 16 {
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
	uid, validOwner := m.steeringOwner(in)
	if !validOwner || !allZero(in[4:6]) || binary.BigEndian.Uint16(in[6:8]) != meterObjectType {
		m.resourceFailure(out, 3)
		return nil
	}
	id := binary.BigEndian.Uint32(in[8:12])
	param := binary.BigEndian.Uint32(in[12:16])
	if op == 0xa00 {
		if len(in) != 144 {
			m.resourceFailure(out, 0x50)
			return nil
		}
		// Bounded, aligned ranges; aliases and cross-VHCA access are absent.
		log := param >> 24
		if id != 0 || log > meterObjectMaxLog || param&0xffffff != 0 || !allZero(in[16:32]) || in[32] != 0 || !allZero(in[36:]) {
			m.resourceFailure(out, 3)
			return nil
		}
		pd := binary.BigEndian.Uint32(in[32:36])
		if !m.resources[resourceKey{0x800, pd}] {
			m.resourceFailure(out, 5)
			return nil
		}
		if m.resourceOwners[resourceKey{0x800, pd}] != uid {
			m.resourceFailure(out, 3)
			return nil
		}
		count := uint32(1) << log
		for base := uint32(0); base+count <= meterObjectLimit; base += count {
			free := true
			for n := uint32(0); n < count; n++ {
				if m.meters[base+n] != nil {
					free = false
					break
				}
			}
			if !free {
				continue
			}
			for n := uint32(0); n < count; n++ {
				m.meters[base+n] = &meterObject{owner: uid, base: base, count: count, pd: pd}
			}
			binary.BigEndian.PutUint32(out[8:12], base)
			return nil
		}
		m.resourceFailure(out, 0xf)
		return nil
	}
	if len(in) != 16 {
		m.resourceFailure(out, 0x50)
		return nil
	}
	obj := m.meters[id]
	if obj == nil || obj.base != id {
		m.resourceFailure(out, 5)
		return nil
	}
	if obj.owner != uid {
		m.resourceFailure(out, 3)
		return nil
	}
	switch op {
	case 0xa02:
		if param >= obj.count {
			m.resourceFailure(out, 3)
			return nil
		}
		if len(out) < 144 {
			m.resourceFailure(out, 0x51)
			return nil
		}
		obj = m.meters[id+param]
		binary.BigEndian.PutUint32(out[8:12], id)
		binary.BigEndian.PutUint32(out[32:36], obj.pd)
		obj.mu.Lock()
		copy(out[80:144], obj.data[:])
		obj.mu.Unlock()
	case 0xa03:
		if param != 0 {
			m.resourceFailure(out, 3)
			return nil
		}
		if m.stcReferences(0x12, id, obj.count) {
			m.resourceFailure(out, 6)
			return nil
		}
		for _, table := range m.tables {
			for _, entry := range table.entries {
				if entry.meter != nil && entry.meter.id >= id && entry.meter.id < id+obj.count {
					m.resourceFailure(out, 6)
					return nil
				}
			}
		}
		for n := uint32(0); n < obj.count; n++ {
			delete(m.meters, id+n)
		}
	default:
		// Meter parameters are programmed through ACCESS_ASO, not MODIFY.
		m.resourceFailure(out, 2)
	}
	return nil
}

// writeMeterASO implements the byte-mask, unconditional write used to program
// representor meters. Validate the entire update before changing either meter.
// Other ASO operations fail explicitly rather than completing a partial write.
func (m *Model) writeMeterASO(sq *nicObject, wqe []byte) bool {
	commit, valid := m.prepareMeterASO(sq, wqe)
	if valid {
		commit()
	}
	return valid
}

func (m *Model) prepareMeterASO(sq *nicObject, wqe []byte) (func(), bool) {
	if len(wqe) != 128 || wqe[0] != 2 {
		return nil, false
	}
	obj := m.meters[binary.BigEndian.Uint32(wqe[12:16])]
	if obj == nil || obj.owner != sq.owner || obj.pd != get32(sq.context[48:], "wq", "pd") {
		return nil, false
	}
	ctrl := wqe[16:64]
	if !allZero(ctrl[:12]) || ctrl[12] != 0x40 || ctrl[13] != 0x11 || ctrl[14] != 0 || ctrl[15] != 0x40 || !allZero(ctrl[16:40]) {
		return nil, false
	}
	mask := binary.BigEndian.Uint64(ctrl[40:48])
	obj.mu.Lock()
	data := obj.data
	obj.mu.Unlock()
	for i := range data {
		if mask&(uint64(1)<<(63-i)) != 0 {
			data[i] = wqe[64+i]
		}
	}
	for offset := 0; offset < 64; offset += 32 {
		p := data[offset : offset+32]
		// Initial implementation accepts single-bucket, green-start packet meters.
		if p[0] != 0 && p[0] != 0xa3 {
			return nil, false
		}
		if !allZero(p[1:8]) || p[8] > 31 || p[10] > 31 || !allZero(p[12:]) {
			return nil, false
		}
	}
	// Only the selected bytes are applied at commit: another update must not
	// be overwritten by the snapshot used for validation. The family guard
	// serializes command validation, completion publication, and retirement.
	return func() {
		obj.mu.Lock()
		defer obj.mu.Unlock()
		for i := range data {
			if mask&(uint64(1)<<(63-i)) != 0 {
				obj.data[i] = data[i]
			}
		}
		for i := range obj.credit {
			if mask&(uint64(0xffffffff)<<(32*(1-i))) != 0 {
				obj.credit[i] = meterCredit{}
			}
		}
	}, true
}

// meterCredit uses bytes as tokens. Packet mode charges 128 bytes per packet;
// CIR is encoded in bits/s, while CBS is encoded in bytes. Elapsed time comes
// from a monotonic clock supplied by the packet-processing boundary.
type meterCredit struct {
	tokens  float64
	updated time.Time
}

func (c meterCredit) consume(parameters []byte, cost float64, now time.Time) (meterCredit, bool) {
	capacity := float64(uint64(parameters[9]) << parameters[8])
	if c.updated.IsZero() {
		c.tokens = capacity
	} else if now.After(c.updated) {
		rate := float64(uint64(parameters[11])*1_000_000_000) / float64(uint64(1)<<parameters[10])
		c.tokens = min(capacity, c.tokens+now.Sub(c.updated).Seconds()*rate)
	}
	if now.After(c.updated) {
		c.updated = now
	}
	if c.tokens < cost {
		return c, false
	}
	c.tokens -= cost
	return c, true
}
