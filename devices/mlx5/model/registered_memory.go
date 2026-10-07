// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"encoding/binary"
)

type registeredKey struct {
	owner  uint16
	memory uint32
	offset uint64
}

// DPDK create_mkey_in overlays UMEM ID/offset at bytes100/104; OFED devx.c
// sets mkey_umem_valid. Only bounded MTT mappings are accepted, never PA/KLM.
func (m *Model) registeredKeyCommand(op uint16, in, out []byte) error {
	if len(out) < 16 {
		m.resourceFailure(out, 0x51)
		return nil
	}
	if !m.initialized {
		m.resourceFailure(out, 4)
		return nil
	}
	uid := binary.BigEndian.Uint16(in[2:4])
	if uid == 0 || !m.userContexts[uid] || !allZero(in[4:8]) {
		m.resourceFailure(out, 3)
		return nil
	}
	if op != 0x200 {
		if len(in) != 16 || in[8] != 0 || !allZero(in[12:]) {
			m.resourceFailure(out, 3)
			return nil
		}
		id := binary.BigEndian.Uint32(in[8:12])
		key := m.registeredKeys[id]
		if key == nil || key.owner != uid {
			m.resourceFailure(out, 5)
			return nil
		}
		if op == 0x202 {
			delete(m.mkeys, id)
			delete(m.registeredKeys, id)
			return nil
		}
		if len(out) < 272 {
			m.resourceFailure(out, 0x51)
			return nil
		}
		copy(out[16:80], m.mkeys[id])
		return nil
	}
	if len(in) != 272 || !allZero(in[8:12]) || in[12] != 0xc0 || !allZero(in[13:16]) || !allZero(in[80:96]) || !allZero(in[112:]) {
		m.resourceFailure(out, 3)
		return nil
	}
	ctx := in[16:80]
	clean := bytes.Clone(ctx)
	for _, name := range []string{"access_mode_1_0", "lw", "lr", "qpn", "mkey_7_0", "pd", "start_addr", "len", "translations_octword_size", "log_page_size"} {
		set(clean, "mkc", name, 0)
	}
	pd := get32(ctx, "mkc", "pd")
	mid := binary.BigEndian.Uint32(in[100:104])
	memory := m.userMemory[mid]
	if !allZero(clean) || get(ctx, "mkc", "access_mode_1_0") != 1 || get(ctx, "mkc", "qpn") != 0xffffff || !m.resources[resourceKey{0x800, pd}] || m.resourceOwners[resourceKey{0x800, pd}] != uid || memory == nil || memory.owner != uid || get(ctx, "mkc", "log_page_size") != uint64(memory.pageShift) {
		m.resourceFailure(out, 3)
		return nil
	}
	start, length := get(ctx, "mkc", "start_addr"), get(ctx, "mkc", "len")
	offset := binary.BigEndian.Uint64(in[104:112])
	mapped, ok := umemExtent(memory, offset, length)
	if !ok || length == 0 || start > ^uint64(0)-length || start&((1<<memory.pageShift)-1) != mapped&((1<<memory.pageShift)-1) {
		m.resourceFailure(out, 3)
		return nil
	}
	pages := ((mapped & ((1 << memory.pageShift) - 1)) + length + (1 << memory.pageShift) - 1) >> memory.pageShift
	words := (pages + 1) / 2
	if uint64(binary.BigEndian.Uint32(in[96:100])) != words || get(ctx, "mkc", "translations_octword_size") != words {
		m.resourceFailure(out, 3)
		return nil
	}
	for id := uint32(1); id <= 64; id++ {
		if m.mkeys[id] == nil {
			m.mkeys[id] = bytes.Clone(ctx)
			m.registeredKeys[id] = &registeredKey{owner: uid, memory: mid, offset: mapped}
			binary.BigEndian.PutUint32(out[8:12], id)
			return nil
		}
	}
	m.resourceFailure(out, 0xf)
	return nil
}

// Validate the entire extent and all page permissions before any packet DMA.
// This follows the existing MTT preflight/page-split design, scoped to owned UMEM.
func (m *Model) receiveKeyRange(uid uint16, key, pd uint32, address, length uint64) bool {
	if !m.keyAllows(key, pd, true) || address > ^uint64(0)-length {
		return false
	}
	registered := m.registeredKeys[key>>8]
	if registered == nil {
		return uid == 0 && m.keyRange(key, pd, address, length, true) || m.userKernelMTTWriteRange(uid, key, pd, address, length)
	}
	if registered.owner != uid {
		return false
	}
	ctx := m.mkeys[key>>8]
	start, size := get(ctx, "mkc", "start_addr"), get(ctx, "mkc", "len")
	if address < start || address-start > size || length > size-(address-start) {
		return false
	}
	memory := m.userMemory[registered.memory]
	if memory == nil || memory.owner != uid {
		return false
	}
	if length == 0 {
		return true
	}
	first := registered.offset + address - start
	last := first + length - 1
	if last>>memory.pageShift >= uint64(len(memory.pages)) {
		return false
	}
	for _, page := range memory.pages[first>>memory.pageShift : (last>>memory.pageShift)+1] {
		if page&2 == 0 {
			return false
		}
	}
	return true
}

func (m *Model) receiveKeyWrite(uid uint16, key, pd uint32, address uint64, data []byte) (bool, error) {
	if !m.receiveKeyRange(uid, key, pd, address, uint64(len(data))) {
		return false, nil
	}
	registered := m.registeredKeys[key>>8]
	if registered == nil {
		return m.keyTransfer(key, pd, address, data, true)
	}
	memory := m.userMemory[registered.memory]
	offset := registered.offset + address - get(m.mkeys[key>>8], "mkc", "start_addr")
	size := uint64(1) << memory.pageShift
	for len(data) > 0 {
		chunk := min(uint64(len(data)), size-(offset&(size-1)))
		n := int(chunk) // #nosec G115 -- chunk is bounded by len(data).
		physical := (memory.pages[offset>>memory.pageShift] &^ uint64(3)) + (offset & (size - 1))
		if err := m.memory.Write(physical, data[:n]); err != nil {
			return false, dmaFailure("write registered receive data", err)
		}
		offset += chunk
		data = data[n:]
	}
	return true, nil
}

// Ordinary ibv_reg_mr registrations use trusted kernel CREATE_MKEY/UMR,
// while their consumers may be DevX queues in the user's protection domain.
// Permit only a live user's own PD and a bounded translated registration;
// physical-address keys cannot cross this boundary. Keep full extent/page
// preflight so a later protected page cannot cause partial packet DMA.
func (m *Model) userKernelMTTWriteRange(uid uint16, key, pd uint32, address, length uint64) bool {
	ctx := m.mkeys[key>>8]
	return uid != 0 && m.userContexts[uid] && m.resources[resourceKey{0x800, pd}] && m.resourceOwners[resourceKey{0x800, pd}] == uid && ctx != nil && get(ctx, "mkc", "access_mode_1_0") == 1 && len(m.mkeyPages[key>>8]) != 0 && m.keyRange(key, pd, address, length, true)
}
