// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import "encoding/binary"

// Firmware counters are always present, independent of optional profiling.
// They belong to the function's serialized model callback, just like its queues.
// Classes are unicast, multicast and broadcast; priorities are VLAN PCP (zero
// for untagged traffic). No PHY, pause, collision or wire-error events are modeled.
type trafficCount struct{ packets, octets uint64 }
type directionCounters struct {
	total    trafficCount
	class    [3]trafficCount
	priority [8]trafficCount
	sizes    [10]uint64
}
type ethernetCounters struct{ rx, tx directionCounters }

func (c *directionCounters) record(frame []byte) {
	class, priority := 0, 0
	if len(frame) >= 6 {
		if frame[0]&1 != 0 {
			class = 1
		}
		if frame[0] == 255 && frame[1] == 255 && frame[2] == 255 && frame[3] == 255 && frame[4] == 255 && frame[5] == 255 {
			class = 2
		}
	}
	if len(frame) >= 16 {
		etherType := binary.BigEndian.Uint16(frame[12:14])
		if etherType == 0x8100 || etherType == 0x88a8 {
			priority = int(frame[14] >> 5)
		}
	}
	for _, count := range []*trafficCount{&c.total, &c.class[class], &c.priority[priority]} {
		count.packets++
		count.octets += uint64(len(frame))
	}
	// Ethernet size buckets include the FCS, which packet transport omits.
	for i, limit := range [...]int{64, 127, 255, 511, 1023, 1518, 2047, 4095, 8191, 10239} {
		if len(frame)+4 <= limit {
			c.sizes[i]++
			break
		}
	}
}

func putCounter(out []byte, offset int, value uint64) {
	binary.BigEndian.PutUint64(out[offset:offset+8], value)
}

func (m *Model) queryVportCounters(in, out []byte) {
	for class, offset := range [...]int{144, 176, 112} {
		rx, tx := m.counters.rx.class[class], m.counters.tx.class[class]
		brx, btx := m.vportCounterBase.rx.class[class], m.vportCounterBase.tx.class[class]
		putCounter(out, offset, rx.packets-brx.packets)
		putCounter(out, offset+8, rx.octets-brx.octets)
		putCounter(out, offset+16, tx.packets-btx.packets)
		putCounter(out, offset+24, tx.octets-btx.octets)
	}
	if in[24]&0x80 != 0 {
		m.vportCounterBase = m.counters
	}
}

func (m *Model) portCounters(write bool, in, out []byte) {
	if len(in) < 272 {
		out[0] = 0x50
		return
	}
	if len(out) < 272 {
		out[0] = 0x51
		return
	}
	p := in[16:272]
	// Only reads of the single software port are supported. Reject clear/write,
	// alternate namespaces and malformed selectors without changing counters.
	if write || p[0] != 0 || p[1] != 1 || p[2] != 0 || p[3]&0xc0 != 0 || !allZero(p[4:7]) || p[7] > 7 || !allZero(p[8:]) {
		out[0] = 3
		return
	}
	group, priority := p[3], p[7]
	if group != 0x10 && priority != 0 {
		out[0] = 3
		return
	}
	rx, tx := &m.counters.rx, &m.counters.tx
	data := out[24:272]
	switch group {
	case 0: // IEEE 802.3
		for offset, value := range map[int]uint64{
			0: tx.total.packets, 8: rx.total.packets,
			32: tx.total.octets, 40: rx.total.octets,
			48: tx.class[1].packets, 56: tx.class[2].packets,
			64: rx.class[1].packets, 72: rx.class[2].packets,
		} {
			putCounter(data, offset, value)
		}
	case 1: // RFC 2863
		for offset, value := range map[int]uint64{
			0: rx.total.octets, 8: rx.class[0].packets,
			40: tx.total.octets, 48: tx.class[0].packets,
			72: rx.class[1].packets, 80: rx.class[2].packets,
			88: tx.class[1].packets, 96: tx.class[2].packets,
		} {
			putCounter(data, offset, value)
		}
	case 2: // RFC 2819 receive counters, including FCS octets
		putCounter(data, 8, rx.total.octets+4*rx.total.packets)
		putCounter(data, 16, rx.total.packets)
		putCounter(data, 24, rx.class[2].packets)
		putCounter(data, 32, rx.class[1].packets)
		for i, value := range rx.sizes {
			putCounter(data, 88+i*8, value)
		}
	case 0x10: // Per-priority traffic; pause/PFC is not modeled.
		r, t := rx.priority[priority], tx.priority[priority]
		putCounter(data, 0, r.octets)
		putCounter(data, 32, r.packets)
		putCounter(data, 40, t.octets)
		putCounter(data, 72, t.packets)
	case 0x12: // Physical-layer errors: no physical signaling in this model.
	default:
		out[0] = 2
		return
	}
	copy(out[16:24], p[:8])
}
