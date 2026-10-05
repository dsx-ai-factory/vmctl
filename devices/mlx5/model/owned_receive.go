// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"encoding/binary"
)

// OFED qp.c creates cyclic RQs with kernel-pinned PAS and the PD's UID,
// then a direct TIR with that UID. DevX UMEM RQ rings are a separate mode.
func (m *Model) ownedReceiveCommand(op uint16, in, out []byte) error {
	if len(out) < 16 {
		m.resourceFailure(out, 0x51)
		return nil
	}
	if !m.initialized {
		m.resourceFailure(out, 4)
		return nil
	}
	uid := binary.BigEndian.Uint16(in[2:4])
	kind, action, layout := objectKind(op)
	if uid == 0 || !m.userContexts[uid] || !allZero(in[4:8]) {
		m.resourceFailure(out, 3)
		return nil
	}

	if kind == 0x908 {
		obj := m.objects[resourceKey{kind, binary.BigEndian.Uint32(in[8:12]) & 0xffffff}]
		if action == 0 && len(in) >= 272 && get(in[32:], "rqc", "hairpin") == 1 || action != 0 && obj != nil && obj.hairpin {
			return m.nicCommand(op, in, out)
		}
	}
	if action == 0 {
		size := 272
		if kind == 0x908 && (len(in) < 272 || get(in[80:272], "wq", "wq_umem_valid") == 0) {
			size = 280
		}
		if len(in) < size || !allZero(in[8:32]) {
			m.resourceFailure(out, 3)
			return nil
		}
		if kind == 0x900 {
			if len(in) != 272 {
				m.resourceFailure(out, 3)
				return nil
			}
			clean := bytes.Clone(in[32:])
			for _, name := range []string{"transport_domain", "inline_rqn", "disp_type", "indirect_table", "rx_hash_fn"} {
				set(clean, "tirc", name, 0)
			}
			targetKind, targetID := uint16(0x908), get32(in[32:], "tirc", "inline_rqn")
			if get(in[32:], "tirc", "disp_type") == 1 {
				targetKind, targetID = 0x916, get32(in[32:], "tirc", "indirect_table")
			}
			// A Toeplitz key is inert for the vendor drop TIR
			// with an empty selector; ordinary outer tuples use rssHash.
			hash := get(in[32:], "tirc", "rx_hash_fn")
			if hash != 0 && (hash != 2 || targetKind != 0x916) {
				m.resourceFailure(out, 3)
				return nil
			}
			if hash == 2 {
				if !validRSSSelectors(in[32:]) {
					m.resourceFailure(out, 3)
					return nil
				}
				clear(section(clean, "tirc", "rx_hash_field_selector_outer"))
				clear(section(clean, "tirc", "rx_hash_field_selector_inner"))
				set(clean, "tirc", "tunneled_offload_en", 0)
				clear(section(clean, "tirc", "rx_hash_toeplitz_key"))
			}
			rq := m.objects[resourceKey{targetKind, targetID}]
			if !allZero(clean) || rq == nil || rq.owner != uid {
				m.resourceFailure(out, 3)
				return nil
			}
		} else {
			clean := bytes.Clone(in[32:80])
			for _, name := range []string{"vsd", "flush_in_error_en", "user_index", "cqn"} {
				set(clean, "rqc", name, 0)
			}
			wq := in[80:272]
			wc := bytes.Clone(wq)
			for _, name := range []string{"pd", "wq_type", "log_wq_stride", "log_wq_sz", "log_wq_pg_sz", "dbr_addr", "wq_umem_valid", "dbr_umem_valid", "wq_umem_id", "dbr_umem_id", "wq_umem_offset"} {
				set(wc, "wq", name, 0)
			}
			stride := get(wq, "wq", "log_wq_stride")
			pd := get32(wq, "wq", "pd")
			if !allZero(clean) || !allZero(wc) || stride < 4 || stride > 8 || !m.resources[resourceKey{0x800, pd}] || m.resourceOwners[resourceKey{0x800, pd}] != uid {
				m.resourceFailure(out, 3)
				return nil
			}
		}
	} else {
		size := 16
		if action == 1 {
			size = 272
		}
		if len(in) != size || !allZero(in[12:16]) || in[8]&15 != 0 {
			m.resourceFailure(out, 3)
			return nil
		}
		if action == 1 {
			if kind == 0x900 {
				m.resourceFailure(out, 2)
				return nil
			}
			clean := bytes.Clone(in[32:])
			state := get(clean, layout, "state")
			set(clean, layout, "state", 0)
			if !allZero(in[16:32]) || !allZero(clean) || state != 0 && state != 1 && state != 3 {
				m.resourceFailure(out, 3)
				return nil
			}
		} else if in[8] != 0 {
			m.resourceFailure(out, 3)
			return nil
		}
	}
	return m.nicCommand(op, in, out)
}
