// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import "encoding/binary"

// qCounterLimit bounds per-function Q counter allocation. Counter ID 0 is
// reserved, matching the flow-counter and resource allocators elsewhere in
// this package.
const qCounterLimit = 64

// qCounterQueryOutSize is the wire size of query_q_counter_out: a status
// header followed by zeroed RoCE/transport statistics fields. This model
// tracks only allocation, not traffic, so every counter reads zero.
const qCounterQueryOutSize = 256

func (m *Model) qCounterCommand(op uint16, in, out []byte) error {
	if len(in) < 16 {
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
	if binary.BigEndian.Uint16(in[6:8]) != 0 {
		out[0] = 3
		return nil
	}
	switch op {
	case opAllocQCounter:
		if len(in) != 16 || !allZero(in[8:16]) {
			out[0] = 3
			return nil
		}
		for id := uint32(1); id <= qCounterLimit; id++ {
			if !m.qCounters[id] {
				m.qCounters[id] = true
				out[11] = byte(id)
				return nil
			}
		}
		out[0] = 0xf
		return nil
	case opDeallocQCounter:
		if len(in) != 16 || !allZero(in[8:11]) || !allZero(in[12:16]) {
			out[0] = 3
			return nil
		}
		id := uint32(in[11])
		if !m.qCounters[id] {
			out[0] = 5
			return nil
		}
		delete(m.qCounters, id)
		return nil
	case opQueryQCounter:
		if len(in) != 32 || !allZero(in[8:24]) || in[24]&0x7f != 0 || !allZero(in[25:31]) {
			out[0] = 3
			return nil
		}
		if len(out) < qCounterQueryOutSize {
			out[0] = 0x51
			return nil
		}
		id := uint32(in[31])
		if !m.qCounters[id] {
			out[0] = 5
			return nil
		}
		// Every counter field beyond the status header is already zero;
		// clear (in[24]&0x80) is a no-op against an always-zero counter.
		return nil
	}
	return nil
}
