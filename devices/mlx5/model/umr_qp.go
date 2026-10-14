// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import "encoding/binary"

// SQs and QPs share the 24-bit doorbell queue number. Reserve the upper half
// for registration QPs so switchdev and DevX SQ growth cannot alias a UMR QP.
// This range is independent of the function's current queue capacity.
const kernelUMRQPBase uint32 = 1 << 23

// kernelUMRQP normalizes the kernel's registration-only QP into the same send
// ring and completion machinery as Ethernet SQs. It does not enable RDMA QPs.
func (m *Model) kernelUMRQP(op uint16, in, out []byte) error {
	if len(out) < 16 {
		m.resourceFailure(out, 0x51)
		return nil
	}
	if len(in) < 16 {
		m.resourceFailure(out, 0x50)
		return nil
	}
	if !m.initialized {
		m.resourceFailure(out, 4)
		return nil
	}
	if !allZero(in[2:8]) {
		m.resourceFailure(out, 3)
		return nil
	}
	if op != 0x500 {
		id := binary.BigEndian.Uint32(in[8:12])
		key := resourceKey{0x500, id}
		obj := m.objects[key]
		if obj == nil {
			m.resourceFailure(out, 5)
			return nil
		}
		if op == 0x501 || op == 0x50a {
			if len(in) != 16 || !allZero(in[12:]) {
				m.resourceFailure(out, 3)
				return nil
			}
			m.cancelSQ(id, obj)
			if op == 0x501 {
				delete(m.objects, key)
			} else {
				obj.qpState = 0
				obj.consumer = 0
				obj.pending = nil
				obj.sent = 0
				set(obj.context, "sqc", "state", 0)
			}
			return nil
		}
		if len(in) != 272 {
			m.resourceFailure(out, 0x50)
			return nil
		}
		if uint16(obj.qpState)+0x502 != op {
			m.resourceFailure(out, 4)
			return nil
		}
		if op == 0x502 {
			pd := get32Field(in[24:256], wireField{0x28, 24})
			if !m.resources[resourceKey{0x800, pd}] || m.resourceOwners[resourceKey{0x800, pd}] != 0 {
				m.resourceFailure(out, 3)
				return nil
			}
			obj.reservedPD = pd
			set(obj.context[48:], "wq", "pd", uint64(pd))
		}
		obj.qpState++
		if obj.qpState == 3 {
			set(obj.context, "sqc", "state", 1)
		}
		return nil
	}
	if len(in) < 280 {
		m.resourceFailure(out, 0x50)
		return nil
	}
	c := in[24:256]
	q := func(offset, width int) uint64 { return getField(c, wireField{offset, width}) }
	pd, uar := get32Field(c, wireField{0x28, 24}), get32Field(c, wireField{0x68, 24})
	sendCQ, recvCQ := get32Field(c, wireField{0x3e8, 24}), get32Field(c, wireField{0x4e8, 24})
	dbr := q(0x500, 64)
	if q(0, 4) != 0 || q(8, 8) != 12 || q(0x49, 4) != 0 || q(0x50, 1) != 0 || q(0x494, 6) != 0 || q(0x683, 1) != 0 || dbr&7 != 0 {
		m.resourceFailure(out, 3)
		return nil
	}
	for _, r := range []resourceKey{{0x800, pd}, {0x802, uar}} {
		if r.kind == 0x800 && r.id == 0 {
			continue
		}
		if !m.resources[r] || m.resourceOwners[r] != 0 {
			m.resourceFailure(out, 3)
			return nil
		}
	}
	for _, id := range []uint32{sendCQ, recvCQ} {
		if m.cqs[id] == nil || m.cqs[id].owner != 0 {
			m.resourceFailure(out, 3)
			return nil
		}
	}
	receive := resourceKey{}
	switch q(0x565, 3) {
	case 0: // Test/empty private receive queue, with no receive WQEs.
	case 1:
		receive = resourceKey{0x705, get32Field(c, wireField{0x568, 24})}
	case 3:
		if id := get32Field(c, wireField{0x568, 24}); id != 0 {
			receive = resourceKey{0x90c, id}
		}
	default:
		m.resourceFailure(out, 3)
		return nil
	}
	if receive.kind != 0 && m.objects[receive] == nil {
		m.resourceFailure(out, 3)
		return nil
	}
	ring, ok := parseRing(in[272:], uint(q(0xa3, 5)), uint(q(0x51, 4)), 6)
	if !ok {
		m.resourceFailure(out, 3)
		return nil
	}
	ctx := make([]byte, 240)
	set(ctx, "sqc", "cqn", uint64(sendCQ))
	set(ctx[48:], "wq", "pd", uint64(pd))
	set(ctx[48:], "wq", "uar_page", uint64(uar))
	for id := kernelUMRQPBase; id < kernelUMRQPBase+64; id++ {
		key := resourceKey{0x500, id}
		if m.objects[key] == nil {
			m.objects[key] = &nicObject{registrationOnly: true, context: ctx, ring: ring, doorbell: dbr, reservedPD: pd, reservedCQ: sendCQ, reservedReceiveCQ: recvCQ, reservedReceive: receive}
			binary.BigEndian.PutUint32(out[8:12], id)
			return nil
		}
	}
	m.resourceFailure(out, 0xf)
	return nil
}
