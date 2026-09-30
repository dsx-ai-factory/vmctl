// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"encoding/binary"
	"slices"
	"time"

	"github.com/nvidia-dev/vmctl/devices/mlx5/internal/limits"
	"github.com/nvidia-dev/vmctl/devices/mlx5/internal/statistics"
)

// flowKey identifies one 5-tuple, or for non-IP traffic one Ethernet
// src/dst/ethertype triple, so concurrent flows get independent switch
// queues: a destination that is momentarily unable to accept one flow's
// packet must never block unrelated flows queued behind it. This is a
// lighter-weight parse than packetMatch: it only extracts the raw bytes
// needed as a map key, skipping packetMatch's bit-packed match_criteria
// layout entirely.
type flowKey struct {
	protocol      byte
	sourceAddr    [16]byte
	destAddr      [16]byte
	sourcePort    uint16
	destPort      uint16
	etherFallback [14]byte
}

func flowKeyFor(frame []byte) flowKey {
	var key flowKey
	if len(frame) < 14 {
		return key
	}
	ether := binary.BigEndian.Uint16(frame[12:14])
	ip := 14
	if (ether == 0x8100 || ether == 0x88a8) && len(frame) >= 18 {
		ether = binary.BigEndian.Uint16(frame[16:18])
		ip = 18
	}
	switch {
	case ether == 0x800 && len(frame) >= ip+20 && frame[ip]>>4 == 4:
		key.protocol = frame[ip+9]
		copy(key.sourceAddr[:4], frame[ip+12:ip+16])
		copy(key.destAddr[:4], frame[ip+16:ip+20])
		if binary.BigEndian.Uint16(frame[ip+6:ip+8])&0x3fff == 0 {
			l4 := ip + int(frame[ip]&15)*4
			if (key.protocol == 6 || key.protocol == 17) && len(frame) >= l4+4 {
				key.sourcePort = binary.BigEndian.Uint16(frame[l4:])
				key.destPort = binary.BigEndian.Uint16(frame[l4+2:])
			}
		}
	case ether == 0x86dd && len(frame) >= ip+40 && frame[ip]>>4 == 6:
		key.protocol = frame[ip+6]
		copy(key.sourceAddr[:], frame[ip+8:ip+24])
		copy(key.destAddr[:], frame[ip+24:ip+40])
		l4 := ip + 40
		if (key.protocol == 6 || key.protocol == 17) && len(frame) >= l4+4 {
			key.sourcePort = binary.BigEndian.Uint16(frame[l4:])
			key.destPort = binary.BigEndian.Uint16(frame[l4+2:])
		}
	default:
		copy(key.etherFallback[:], frame[:14])
	}
	return key
}

// switchFlowQueue is one flow's FIFO of packets awaiting delivery through
// the eswitch. Model.switchFlows holds one of these per active flowKey;
// Model.switchFlowOrder is their round-robin service order.
type switchFlowQueue struct {
	packets []switchPacket
}

type switchPacket struct {
	source uint16
	sqn    uint32
	frame  []byte
}

type sfPacketLink struct {
	parent   *Model
	function uint16
	rx       [][]byte
	stats    *statistics.Counters
}

func (l *sfPacketLink) TryTransmit(frame []byte) bool {
	return l.parent.enqueueSwitch(l.function, 0, frame)
}

func (l *sfPacketLink) TryReceive() ([]byte, bool) {
	if len(l.rx) == 0 {
		return nil, false
	}
	frame := l.rx[0]
	l.rx[0] = nil
	l.rx = l.rx[1:]
	l.stats.Queue(uint64(len(l.rx)))
	l.parent.schedule(packetWork{model: l.parent, kind: workSwitch})
	return frame, true
}

func (m *Model) switchVportExists(vport uint16) bool {
	if vport == m.managerVport() || vport == 0xffff {
		return true
	}
	if m.embedded && m.hostFunctions != nil && vport <= m.hostFunctions.total {
		return true
	}
	sf := m.sfFor(vport)
	return sf != nil && sf.model != nil
}

func (m *Model) enqueueSwitch(source uint16, sqn uint32, frame []byte) bool {
	if m.switchDepth >= limits.SoftwareQueueDepth {
		m.stats.Add(statistics.QueueFullRejections, 1)
		return false
	}
	key := flowKeyFor(frame)
	q := m.switchFlows[key]
	if q == nil {
		if m.switchFlows == nil {
			m.switchFlows = make(map[flowKey]*switchFlowQueue)
		}
		q = &switchFlowQueue{}
		m.switchFlows[key] = q
		m.switchFlowOrder = append(m.switchFlowOrder, key)
	}
	q.packets = append(q.packets, switchPacket{source, sqn, bytes.Clone(frame)})
	m.switchDepth++
	m.stats.Queue(uint64(m.switchDepth)) // #nosec G115 -- switchDepth only ever moves by matched +1/-1 pairs bounded by SoftwareQueueDepth; never negative.
	m.schedule(packetWork{model: m, kind: workSwitch})
	return true
}

func (m *Model) validFlowMask(mask []byte) bool {
	if !m.sfSupported {
		return validMatchMask(mask)
	}
	copyMask := bytes.Clone(mask)
	for i := 208; i < 240; i++ {
		copyMask[i] = 0
	}
	set(copyMask[64:], "fte_match_set_misc", "source_sqn", 0)
	set(copyMask[64:], "fte_match_set_misc", "source_port", 0)
	return validMatchMask(copyMask)
}

func switchMatch(packet switchPacket) [512]byte {
	match := packetMatch(packet.frame)
	set(match[64:], "fte_match_set_misc", "source_port", uint64(packet.source))
	set(match[64:], "fte_match_set_misc", "source_sqn", uint64(packet.sqn))
	return match
}

func (m *Model) discardSFPackets(function uint16) {
	discard := func(packet switchPacket) bool {
		if packet.source == function {
			return true
		}
		hit := m.lookupFlow(m.fdbRoot, switchMatch(packet))
		return hit != nil && hit.kind == 0 && hit.destination == uint32(function)
	}
	for _, key := range m.switchFlowOrder {
		q := m.switchFlows[key]
		if q == nil {
			continue
		}
		before := len(q.packets)
		q.packets = slices.DeleteFunc(q.packets, discard)
		m.switchDepth -= before - len(q.packets)
	}
	m.pruneEmptySwitchFlows()
	m.stats.Queue(uint64(m.switchDepth)) // #nosec G115 -- switchDepth only ever moves by matched +1/-1 pairs bounded by SoftwareQueueDepth; never negative.
}

// pruneEmptySwitchFlows drops flow queues that have drained completely, so a
// long-lived device does not accumulate one map entry per distinct flow it
// has ever seen. m.switchNextFlow is clamped afterward since the round-robin
// cursor may now point past the (shorter) order slice.
func (m *Model) pruneEmptySwitchFlows() {
	m.switchFlowOrder = slices.DeleteFunc(m.switchFlowOrder, func(key flowKey) bool {
		q := m.switchFlows[key]
		empty := q == nil || len(q.packets) == 0
		if empty {
			delete(m.switchFlows, key)
		}
		return empty
	})
	if len(m.switchFlowOrder) == 0 {
		m.switchNextFlow = 0
	} else {
		m.switchNextFlow %= len(m.switchFlowOrder)
	}
}

// pendingSwitchPackets flattens every flow queue in round-robin order, for
// test inspection only. Production dispatch (workSwitch) always reads
// per-flow queues directly and never this flattened view.
func (m *Model) pendingSwitchPackets() []switchPacket {
	var all []switchPacket
	for _, key := range m.switchFlowOrder {
		if q := m.switchFlows[key]; q != nil {
			all = append(all, q.packets...)
		}
	}
	return all
}

// forwardSwitch delivers one packet to its steered destination and always
// reports it consumed, even when the destination could not accept it right
// now: every such case counts the drop against a real statistic first
// (receive's countOutOfBuffer/RXNoBuffer, or QueueFullDrops here), which is
// what makes it visible to the guest driver, matching real hardware's
// rx_out_of_buffer semantics. An earlier version held an unconsumed packet
// for indefinite retry instead of dropping it. That added nothing beyond
// what the counters above already provide, and proved actively harmful
// under concurrent flows on real mlx5 hardware (PR #210's testing): a
// destination that is only briefly unable to accept one packet could still
// back up a queue for tens of seconds, which TCP reads as sustained loss and
// answers by pinning every affected stream's congestion window at its
// minimum - far worse than the clean, prompt loss real hardware produces
// under genuine buffer exhaustion. Drop once, promptly, counted; never hold.
// The per-flow queues above stay in place independent of this: they keep
// unrelated flows from waiting behind each other's turn in line even though
// nothing blocks indefinitely anymore, and they are cheap insurance against
// any future destination type that needs to hold instead of drop.
func (m *Model) forwardSwitch(packet switchPacket) (bool, error) {
	hit, match, evaluation := m.evaluateFlow(m.fdbRoot, switchMatch(packet), packet.frame, time.Now())
	// Every path commits the flow's meter/counter evaluation except a
	// transient software-queue-full drop: that is an artifact of our own
	// backpressure limits, not a real hardware forwarding decision, and
	// must not consume meter credit or increment flow counters.
	backpressured := false
	defer func() {
		if !backpressured {
			evaluation.commit()
		}
	}()
	if hit == nil {
		m.stats.Add(statistics.SwitchNoMatch, 1)
		return true, nil
	}
	if hit.kind != 0 {
		m.stats.Add(statistics.SwitchUnavailable, 1)
		return true, nil
	}
	switch {
	case hit.destination == 0xffff:
		if !m.linkUp() {
			m.stats.Add(statistics.SwitchUnavailable, 1)
			return true, nil
		}
		if !m.link.TryTransmit(packet.frame) {
			backpressured = true
			m.stats.Add(statistics.QueueFullDrops, 1)
			return true, nil
		}
		return true, nil
	case hit.destination == uint32(m.managerVport()):
		rqn, flowTag := m.steerMatch(match)
		rq := m.objects[resourceKey{0x908, rqn}]
		if rq == nil || get(rq.context, "rqc", "state") != 1 {
			m.stats.Add(statistics.RXNoQueue, 1)
			return true, nil
		}
		if _, err := m.receive(rq, packet.frame, flowTag); err != nil {
			set(rq.context, "rqc", "state", 3)
			return true, err
		}
		return true, nil
	default:
		if m.embedded && m.hostFunctions != nil && hit.destination <= uint32(m.hostFunctions.total) {
			h := m.hostFunctions
			link := h.links[hit.destination]
			if hit.destination > uint32(h.count) || link == nil || !h.gate || !h.ports[hit.destination].enabled || h.ports[hit.destination].port.vportAdmin == 0 {
				m.stats.Add(statistics.SwitchUnavailable, 1)
				return true, nil
			}
			if !link.TryTransmit(packet.frame) {
				backpressured = true
				m.stats.Add(statistics.QueueFullDrops, 1)
				return true, nil
			}
			h.ports[hit.destination].counters.rx.record(packet.frame)
			return true, nil
		}
		if hit.destination > 65535 {
			m.stats.Add(statistics.SwitchUnavailable, 1)
			return true, nil
		}
		sf := m.sfFor(uint16(hit.destination))
		if sf == nil || sf.model == nil || sf.state != sfInUse || !sf.model.initialized || !sf.model.linkUp() {
			m.stats.Add(statistics.SwitchUnavailable, 1)
			return true, nil
		}
		link := sf.model.link.(*sfPacketLink)
		if len(link.rx) >= limits.SoftwareQueueDepth {
			backpressured = true
			sf.model.stats.Add(statistics.QueueFullRejections, 1)
			return true, nil
		}
		link.rx = append(link.rx, bytes.Clone(packet.frame))
		sf.model.stats.Queue(uint64(len(link.rx)))
		sf.model.schedule(packetWork{model: sf.model, kind: workReceive})
	}
	return true, nil
}
