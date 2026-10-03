// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"encoding/binary"
)

type commandShape struct{ input, output int }

var nicCommands = map[uint16]commandShape{
	0x200: {272, 16}, 0x201: {16, 272}, 0x202: {16, 16},
	0x400: {280, 16}, 0x401: {16, 16}, 0x402: {16, 272},
	0x900: {272, 16}, 0x901: {272, 16}, 0x902: {16, 16}, 0x903: {16, 272},
	0x904: {280, 16}, 0x905: {272, 16}, 0x906: {16, 16}, 0x907: {16, 272},
	0x908: {280, 16}, 0x909: {272, 16}, 0x90a: {16, 16}, 0x90b: {16, 272},
	0x912: {192, 16}, 0x914: {16, 16}, 0x915: {16, 192},
	0x916: {276, 16}, 0x917: {276, 16}, 0x918: {16, 16}, 0x919: {16, 272},
}

type nicObject struct {
	owner    uint16
	context  []byte
	ring     dmaRing
	consumer uint32
	pending  [][]byte
	sent     int
	wait     waitReason
}
type completionQueue struct {
	context     [64]byte
	ring        dmaRing
	producer    uint32
	armed       bool
	armConsumer uint32
}

func (m *Model) nicCommand(op uint16, in, out []byte) error {
	shape := nicCommands[op]
	if len(in) < shape.input {
		out[0] = 0x50
		return nil
	}
	if len(out) < shape.output {
		out[0] = 0x51
		return nil
	}
	if !m.initialized {
		out[0] = 4
		return nil
	}
	if binary.BigEndian.Uint16(in[6:8]) != 0 {
		out[0] = 3
		return nil
	}
	switch op {
	case 0x200, 0x201, 0x202:
		m.mkeyCommand(op, in, out)
	case 0x400, 0x401, 0x402:
		m.cqCommand(op, in, out)
	default:
		m.objectCommand(op, in, out)
	}
	return nil
}

func (m *Model) mkeyCommand(op uint16, in, out []byte) {
	id := binary.BigEndian.Uint32(in[8:12]) & 0xffffff
	if op != 0x200 {
		ctx, exists := m.mkeys[id]
		if !exists {
			out[0] = 5
			return
		}
		if op == 0x202 {
			delete(m.mkeys, id)
		} else {
			copy(out[16:80], ctx)
		}
		return
	}
	ctx := section(in, "create_mkey_in", "memory_key_mkey_entry")
	if get(ctx, "mkc", "access_mode_1_0") != 0 || get(ctx, "mkc", "access_mode_4_2") != 0 || get(ctx, "mkc", "free") != 0 || get(ctx, "mkc", "length64") != 1 || get(ctx, "mkc", "qpn") != 0xffffff || !m.resources[resourceKey{0x800, get32(ctx, "mkc", "pd")}] {
		out[0] = 3
		return
	}
	for id := uint32(1); id <= 64; id++ {
		if m.mkeys[id] == nil {
			m.mkeys[id] = bytes.Clone(ctx)
			binary.BigEndian.PutUint32(out[8:12], id)
			return
		}
	}
	out[0] = 0xf
}

func (m *Model) keyAllows(key, pd uint32, write bool) bool {
	ctx := m.mkeys[key>>8]
	if ctx == nil || get(ctx, "mkc", "mkey_7_0") != uint64(key&255) || get(ctx, "mkc", "pd") != uint64(pd) {
		return false
	}
	permission := "lr"
	if write {
		permission = "lw"
	}
	return get(ctx, "mkc", permission) != 0
}

func (m *Model) cqCommand(op uint16, in, out []byte) {
	id := binary.BigEndian.Uint32(in[8:12]) & 0xffffff
	if op != 0x400 {
		cq := m.cqs[id]
		if cq == nil {
			out[0] = 5
			return
		}
		if op == 0x401 {
			for key, obj := range m.objects {
				if key.kind == 0x904 || key.kind == 0x908 {
					layout := "sqc"
					if key.kind == 0x908 {
						layout = "rqc"
					}
					if get(obj.context, layout, "cqn") == uint64(id) {
						out[0] = 6
						return
					}
				}
			}
			delete(m.cqs, id)
			m.releaseNICID(0x400, id)
		} else {
			copy(out[16:80], cq.context[:])
			set(out[16:80], "cqc", "producer_counter", uint64(cq.producer&0xffffff))
		}
		return
	}
	ctx := in[16:80]
	logStride := uint(get(ctx, "cqc", "cqe_sz")) + 6
	ring, ok := parseRing(in[272:], uint(get(ctx, "cqc", "log_page_size")), uint(get(ctx, "cqc", "log_cq_size")), logStride)
	eqn := get(ctx, "cqc", "c_eqn_or_apu_element")
	if !ok || logStride > 7 || eqn > 255 || m.eqs[byte(eqn)] == nil || !m.resources[resourceKey{0x802, get32(ctx, "cqc", "uar_page")}] || get(ctx, "cqc", "page_offset") != 0 || get(ctx, "cqc", "cqe_comp_en") != 0 || get(ctx, "cqc", "dbr_addr")&7 != 0 {
		out[0] = 3
		return
	}
	if id := m.allocateNICID(0x400); id != 0 {
		cq := &completionQueue{ring: ring}
		copy(cq.context[:], ctx)
		m.cqs[id] = cq
		binary.BigEndian.PutUint32(out[8:12], id)
		return
	}
	out[0] = 0xf
}

func objectKind(op uint16) (kind uint16, action int, layout string) {
	switch {
	case op >= 0x900 && op <= 0x903:
		return 0x900, int(op - 0x900), "tirc"
	case op >= 0x904 && op <= 0x907:
		return 0x904, int(op - 0x904), "sqc"
	case op >= 0x908 && op <= 0x90b:
		return 0x908, int(op - 0x908), "rqc"
	case op >= 0x912 && op <= 0x915:
		return 0x912, int(op - 0x912), "tisc"
	default:
		return 0x916, int(op - 0x916), "rqtc"
	}
}

func (m *Model) objectCommand(op uint16, in, out []byte) {
	kind, action, layout := objectKind(op)
	uid := binary.BigEndian.Uint16(in[2:4])
	id := binary.BigEndian.Uint32(in[8:12]) & 0xffffff
	key := resourceKey{kind, id}
	obj := m.objects[key]
	if action != 0 && (obj == nil || obj.owner != uid) {
		out[0] = 5
		return
	}
	if action == 2 {
		if m.objectReferenced(kind, id) {
			out[0] = 6
			return
		}
		m.cancelSQ(id, obj)
		delete(m.objects, key)
		m.releaseNICID(kind, id)
		return
	}
	if action == 3 {
		copy(out[32:], obj.context)
		return
	}
	ctx := bytes.Clone(in[32:])
	if action == 1 {
		if kind == 0x904 || kind == 0x908 {
			mask := binary.BigEndian.Uint64(in[16:24])
			allowed := uint64(0)
			if kind == 0x908 {
				allowed = 2
			}
			if mask&^allowed != 0 {
				out[0] = 3
				return
			}
			oldState := uint64(in[8] >> 4)
			state := get(ctx, layout, "state")
			if get(obj.context, layout, "state") != oldState || state > 3 {
				out[0] = 4
				return
			}
			// Queue transitions cannot replace the queue's DMA addresses or ownership.
			set(obj.context, layout, "state", state)
			if kind == 0x908 && mask&2 != 0 {
				set(obj.context, layout, "vsd", get(ctx, layout, "vsd"))
			}
			if kind == 0x904 && state != 1 {
				m.cancelSQ(id, obj)
			}
			if state == 0 {
				obj.consumer = 0
				obj.pending = nil
				obj.sent = 0
			}
			return
		}
		if kind == 0x900 {
			mask := binary.BigEndian.Uint64(in[16:24])
			if mask&^uint64(1<<4) != 0 {
				out[0] = 3
				return
			}
			if mask != 0 {
				set(obj.context, layout, "self_lb_block", get(ctx, layout, "self_lb_block"))
			}
			return
		}
	}
	var ring dmaRing
	switch kind {
	case 0x904, 0x908:
		wq := ctx[48:]
		cq := get32(ctx, layout, "cqn")
		var ok bool
		ring, ok = parseRing(wq[192:], uint(get(wq, "wq", "log_wq_pg_sz")), uint(get(wq, "wq", "log_wq_sz")), uint(get(wq, "wq", "log_wq_stride")))
		if !ok || get(wq, "wq", "wq_type") != 1 || (!m.resources[resourceKey{0x800, get32(wq, "wq", "pd")}] && !(kind == 0x908 && get(wq, "wq", "pd") == 0)) || m.cqs[cq] == nil || get(ctx, layout, "state") != 0 || get(wq, "wq", "page_offset") != 0 || get(wq, "wq", "dbr_addr")&7 != 0 {
			out[0] = 3
			return
		}
		if kind == 0x904 && (ring.logStride != 6 || !m.resources[resourceKey{0x802, get32(wq, "wq", "uar_page")}]) {
			out[0] = 3
			return
		}
		if kind == 0x904 && (get(ctx, layout, "tis_lst_sz") > 1 || get(ctx, layout, "tis_lst_sz") == 1 && m.objects[resourceKey{0x912, get32(ctx, layout, "tis_num_0")}] == nil) {
			out[0] = 3
			return
		}
	case 0x912:
		if key := (resourceKey{0x816, get32(ctx, layout, "transport_domain")}); !m.resources[key] || m.resourceOwners[key] != uid {
			out[0] = 3
			return
		}
	case 0x900:
		if key := (resourceKey{0x816, get32(ctx, layout, "transport_domain")}); !m.resources[key] || m.resourceOwners[key] != uid {
			out[0] = 3
			return
		}
		mode := get(ctx, layout, "disp_type")
		if mode == 0 {
			if m.objects[resourceKey{0x908, get32(ctx, layout, "inline_rqn")}] == nil {
				out[0] = 3
				return
			}
		} else if mode == 1 {
			if m.objects[resourceKey{0x916, get32(ctx, layout, "indirect_table")}] == nil {
				out[0] = 3
				return
			}
		} else {
			out[0] = 3
			return
		}
	case 0x916:
		count := get(ctx, layout, "rqt_actual_size")
		maximum := get(ctx, layout, "rqt_max_size")
		if action == 1 {
			if binary.BigEndian.Uint64(in[16:24]) != 1 {
				out[0] = 3
				return
			}
			maximum = get(obj.context, layout, "rqt_max_size")
			set(ctx, layout, "rqt_max_size", maximum)
		}
		if maximum > 128 || count == 0 || count > maximum || count&(count-1) != 0 || uint64(len(ctx)) != 240+count*4 {
			out[0] = 3
			return
		}
		for i := uint64(0); i < count; i++ {
			rqn := binary.BigEndian.Uint32(ctx[240+i*4:]) & 0xffffff
			if m.objects[resourceKey{0x908, rqn}] == nil {
				out[0] = 3
				return
			}
		}
	}
	if action == 1 {
		obj.context = ctx
		return
	}
	if id := m.allocateNICID(kind); id != 0 {
		m.objects[resourceKey{kind, id}] = &nicObject{context: ctx, ring: ring, owner: uid}
		binary.BigEndian.PutUint32(out[8:12], id)
		return
	}
	out[0] = 0xf
}

func (m *Model) objectReferenced(kind uint16, id uint32) bool {
	if kind == 0x900 {
		for _, table := range m.tables {
			for _, entry := range table.entries {
				if entry.kind == 2 && entry.destination == id {
					return true
				}
			}
		}
	}
	for key, obj := range m.objects {
		if kind == 0x912 && key.kind == 0x904 && get(obj.context, "sqc", "tis_num_0") == uint64(id) {
			return true
		}
		if key.kind == 0x900 {
			if kind == 0x908 && get(obj.context, "tirc", "disp_type") == 0 && get(obj.context, "tirc", "inline_rqn") == uint64(id) {
				return true
			}
			if kind == 0x916 && get(obj.context, "tirc", "disp_type") == 1 && get(obj.context, "tirc", "indirect_table") == uint64(id) {
				return true
			}
		}
		if kind == 0x908 && key.kind == 0x916 {
			for offset := 240; offset < len(obj.context); offset += 4 {
				if binary.BigEndian.Uint32(obj.context[offset:])&0xffffff == id {
					return true
				}
			}
		}
	}
	return false
}

// allocateNICID preserves lowest-free-ID allocation without scanning the occupied
// prefix again for every queue. Deletion rewinds the hint, and reset clears it.
func (m *Model) allocateNICID(kind uint16) uint32 {
	if m.nextNICIDs == nil {
		m.nextNICIDs = make(map[uint16]uint32)
	}
	limit := m.objectLimit(kind)
	for id := max(uint32(1), m.nextNICIDs[kind]); id <= limit; id++ {
		occupied := m.objects[resourceKey{kind, id}] != nil
		if kind == 0x400 {
			occupied = m.cqs[id] != nil
		}
		if !occupied {
			m.nextNICIDs[kind] = id + 1
			return id
		}
	}
	return 0
}

func (m *Model) releaseNICID(kind uint16, id uint32) {
	if id < m.nextNICIDs[kind] {
		m.nextNICIDs[kind] = id
	}
}
