// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"bytes"
	"encoding/binary"
)

// kernelReceiveResource models the two reserved, empty receive resources the
// verbs driver binds to its registration-only UMR QP. It does not enable XRC
// traffic: no packet steering target may reference these objects.
func (m *Model) kernelReceiveResource(op uint16, in, out []byte) error {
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
	kind := uint16(0x705)
	if op == 0x90c || op == 0x90e {
		kind = 0x90c
	}
	if op == 0x706 || op == 0x90e {
		id := binary.BigEndian.Uint32(in[8:12])
		key := resourceKey{kind, id}
		if len(in) != 16 || in[8] != 0 || !allZero(in[12:]) {
			m.resourceFailure(out, 3)
			return nil
		}
		if m.objects[key] == nil {
			m.resourceFailure(out, 5)
			return nil
		}
		for _, obj := range m.objects {
			if obj.reservedReceive == key {
				m.resourceFailure(out, 6)
				return nil
			}
		}
		delete(m.objects, key)
		return nil
	}
	if len(in) != 280 {
		m.resourceFailure(out, 0x50)
		return nil
	}
	var logSize, logStride, logPage uint
	var pd, cq, xrcd uint32
	var doorbell uint64
	if kind == 0x705 {
		// xrc_srqc: log size at bit 4, stride at 0x25, PD at 0xc8.
		c := in[16:80]
		logSize = uint(c[0] & 15)
		logStride = uint(c[4]&7) + 4
		logPage = uint(c[16] & 63)
		pd = binary.BigEndian.Uint32(c[24:28]) & 0xffffff
		cq = binary.BigEndian.Uint32(c[8:12]) & 0xffffff
		xrcd = binary.BigEndian.Uint32(c[4:8]) & 0xffffff
		doorbell = binary.BigEndian.Uint64(c[40:48])
		if c[0]>>4 != 0 || c[4]&0xf8 != 0 || c[8] != 0 || m.cqs[cq] == nil || m.cqs[cq].owner != 0 || !m.resources[resourceKey{0x80e, xrcd}] {
			m.resourceFailure(out, 3)
			return nil
		}
	} else {
		wq := in[80:]
		logSize = uint(get(wq, "wq", "log_wq_sz"))
		logStride = uint(get(wq, "wq", "log_wq_stride"))
		logPage = uint(get(wq, "wq", "log_wq_pg_sz"))
		pd = get32(wq, "wq", "pd")
		doorbell = get(wq, "wq", "dbr_addr")
		if in[33]>>4 != 1 || get(wq, "wq", "wq_type") != 0 || get(wq, "wq", "page_offset") != 0 || get(wq, "wq", "wq_umem_valid") != 0 || get(wq, "wq", "dbr_umem_valid") != 0 {
			m.resourceFailure(out, 3)
			return nil
		}
	}
	ring, ok := parseRing(in[272:], logPage, logSize, logStride)
	if !ok || logSize != 1 || logStride != 5 || doorbell&7 != 0 || !m.resources[resourceKey{0x800, pd}] || m.resourceOwners[resourceKey{0x800, pd}] != 0 {
		m.resourceFailure(out, 3)
		return nil
	}
	for id := uint32(1); id <= 2; id++ {
		key := resourceKey{kind, id}
		if m.objects[key] == nil {
			m.objects[key] = &nicObject{context: bytes.Clone(in[16:272]), ring: ring, doorbell: doorbell, reservedPD: pd, reservedCQ: cq, reservedXRCD: xrcd}
			binary.BigEndian.PutUint32(out[8:12], id)
			return nil
		}
	}
	m.resourceFailure(out, 0xf)
	return nil
}
