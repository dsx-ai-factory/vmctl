// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"bytes"
	"encoding/binary"
)

var umrFields = map[uint]string{
	0: "len", 1: "log_page_size", 6: "start_addr", 7: "pd", 8: "en_rinval", 9: "expected_sigerr_count", 12: "bsf_en", 13: "mkey_7_0", 14: "qpn", 17: "lr", 18: "lw", 19: "rr", 20: "rw", 21: "a", 23: "small_fence_on_rdma_read_response", 25: "relaxed_ordering_write", 29: "free", 47: "relaxed_ordering_read",
}

// applyUMR updates a bounded MTT key only from the kernel's registration QP.
// Publish the context and translations together after validation and DMA.
func (m *Model) applyUMR(sq *nicObject, w []byte) (bool, error) {
	if !sq.registrationOnly || len(w) < 128 {
		return false, nil
	}
	key := binary.BigEndian.Uint32(w[12:16])
	id := key >> 8
	old := m.mkeys[id]
	pages := m.mkeyPages[id]
	if old == nil || pages == nil || get(old, "mkc", "mkey_7_0") != uint64(key&255) {
		return false, nil
	}
	flags := w[16]
	if flags&15 != 0 || flags&0x60 == 0x60 || flags&0x20 != 0 && get(old, "mkc", "free") == 0 || flags&0x40 != 0 && get(old, "mkc", "free") != 0 {
		return false, nil
	}
	mask := binary.BigEndian.Uint64(w[24:32])
	ctx := bytes.Clone(old)
	for bit, name := range umrFields {
		if mask&(uint64(1)<<bit) != 0 {
			set(ctx, "mkc", name, get(w[64:128], "mkc", name))
			mask &^= uint64(1) << bit
		}
	}
	if mask != 0 || !m.resources[resourceKey{0x800, get32(ctx, "mkc", "pd")}] || get(ctx, "mkc", "log_page_size") < 12 || get(ctx, "mkc", "log_page_size") > 30 || get(ctx, "mkc", "length64") != 0 {
		return false, nil
	}
	count := uint64(binary.BigEndian.Uint16(w[20:22])) * 2
	offset := uint64(0)
	if flags&0x10 != 0 {
		offset = (uint64(binary.BigEndian.Uint32(w[32:36]))<<16 | uint64(binary.BigEndian.Uint16(w[22:24]))) * 2
	}
	// The kernel transfers MTTs in 64-byte units even when the key has
	// fewer entries. Permit only the final alignment padding; it must be
	// zero and must never extend the key's translation capacity.
	capacity := uint64(len(pages))
	padded := (capacity + 7) &^ uint64(7)
	if offset > capacity || count > padded-offset {
		return false, nil
	}
	var data []byte
	if count != 0 {
		if flags&0x80 != 0 {
			if uint64(len(w)) < 128+count*8 {
				return false, nil
			}
			data = w[128 : 128+count*8]
		} else {
			if len(w) != 144 || uint64(binary.BigEndian.Uint32(w[128:132])) < count*8 {
				return false, nil
			}
			data = make([]byte, count*8)
			ok, err := m.keyTransfer(binary.BigEndian.Uint32(w[132:136]), get32(sq.context[48:], "wq", "pd"), binary.BigEndian.Uint64(w[136:144]), data, false)
			if err != nil || !ok {
				return false, err
			}
		}
	}
	entries := min(count, capacity-offset)
	if !allZero(data[entries*8:]) {
		return false, nil
	}
	next := append([]uint64(nil), pages...)
	for i := uint64(0); i < entries; i++ {
		next[offset+i] = binary.BigEndian.Uint64(data[i*8:])
	}
	if get(ctx, "mkc", "free") == 0 {
		start, length := get(ctx, "mkc", "start_addr"), get(ctx, "mkc", "len")
		shift := uint(get(ctx, "mkc", "log_page_size"))
		size := uint64(1) << shift
		if length == 0 || start > ^uint64(0)-length || length > uint64(len(next))*size-(start&(size-1)) {
			return false, nil
		}
		n := ((start & (size - 1)) + length + size - 1) >> shift
		for _, p := range next[:n] {
			if p & ^uint64(3) == 0 || p&(size-1) & ^uint64(3) != 0 || p & ^uint64(3) > ^uint64(0)-size+1 {
				return false, nil
			}
		}
	}
	m.mkeys[id], m.mkeyPages[id] = ctx, next
	return true, nil
}

// keyRange checks the entire span before any packet DMA, including page access.
func (m *Model) keyRange(key, pd uint32, address, length uint64, write bool) bool {
	if !m.keyAllows(key, pd, write) || address > ^uint64(0)-length {
		return false
	}
	ctx := m.mkeys[key>>8]
	if get(ctx, "mkc", "access_mode_1_0") == 0 {
		return true
	}
	start, size := get(ctx, "mkc", "start_addr"), get(ctx, "mkc", "len")
	if address < start || address-start > size || length > size-(address-start) {
		return false
	}
	if length == 0 {
		return true
	}
	shift := uint(get(ctx, "mkc", "log_page_size"))
	pageSize := uint64(1) << shift
	first := (address - (start & ^(pageSize - 1))) >> shift
	last := (address - (start & ^(pageSize - 1)) + length - 1) >> shift
	pages := m.mkeyPages[key>>8]
	if last >= uint64(len(pages)) {
		return false
	}
	access := uint64(1)
	if write {
		access = 2
	}
	for _, p := range pages[first : last+1] {
		if p&access == 0 {
			return false
		}
	}
	return true
}

func (m *Model) keyTransfer(key, pd uint32, address uint64, data []byte, write bool) (bool, error) {
	if !m.keyRange(key, pd, address, uint64(len(data)), write) {
		return false, nil
	}
	ctx := m.mkeys[key>>8]
	for len(data) > 0 {
		physical, n := address, len(data)
		if get(ctx, "mkc", "access_mode_1_0") == 1 {
			shift := uint(get(ctx, "mkc", "log_page_size"))
			size := uint64(1) << shift
			base := get(ctx, "mkc", "start_addr") & ^(size - 1)
			physical = (m.mkeyPages[key>>8][(address-base)>>shift] & ^uint64(3)) + (address & (size - 1))
			n = int(min(uint64(n), size-(address&(size-1)))) // #nosec G115 -- min is bounded by the nonnegative slice length n.
		}
		var err error
		if write {
			err = m.memory.Write(physical, data[:n])
		} else {
			err = m.memory.Read(physical, data[:n])
		}
		if err != nil {
			return false, dmaFailure("transfer registered memory", err)
		}
		data = data[n:]
		address += uint64(n)
	}
	return true, nil
}
