// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"encoding/binary"
	"github.com/nvidia-dev/vmctl/pkg/device"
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
	buffer  []switchPacket // retains storage when the active FIFO advances
}

type switchPacket struct {
	owned          bool // frame is exclusively owned; release or transfer exactly once
	flowTag        uint32
	source         uint16
	sqn            uint32
	frame          []byte
	metadata       *[32]byte
	queuedMetadata [32]byte // enqueue snapshots metadata without retaining caller storage
	registerB      uint32
	hairpinHops    byte
}

type sfPacketLink struct {
	parent   *Model
	function uint16
	rx       [][]byte
	stats    *statistics.Counters
}

func (l *sfPacketLink) TryTransmit(frame []byte) bool {
	return l.TransmitResult(frame) == device.SendQueued
}
func (l *sfPacketLink) TransmitResult(frame []byte) device.SendResult {
	if len(frame) < 14 || len(frame) > limits.MaxFrame {
		return device.SendInvalid
	}
	if l.parent.enqueueSwitch(l.function, 0, frame) {
		return device.SendQueued
	}
	return device.SendFull
}

func (l *sfPacketLink) TryReceive() ([]byte, bool) {
	if len(l.rx) == 0 {
		return nil, false
	}
	frame := l.rx[0]
	l.rx[0] = nil
	l.rx = l.rx[1:]
	l.stats.Add(statistics.QueueDelivered, 1)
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
	return m.enqueueSwitchMetadata(source, sqn, frame, nil, 0)
}
func (m *Model) enqueueSwitchMetadata(source uint16, sqn uint32, frame []byte, metadata *[32]byte, registerB uint32) bool {
	return m.enqueueSwitchPacket(switchPacket{source: source, sqn: sqn, frame: frame, metadata: metadata, registerB: registerB})
}

// enqueueSwitchConsume consumes frame, including when admission is rejected.
func (m *Model) enqueueSwitchConsume(source uint16, sqn uint32, frame []byte) bool {
	return m.enqueueSwitchPacket(switchPacket{source: source, sqn: sqn, frame: frame, owned: true})
}

func (m *Model) enqueueSwitchPacket(packet switchPacket) bool {
	if m.switchDepth >= limits.SoftwareQueueDepth {
		if packet.owned {
			device.ReleasePacketConsume(packet.frame)
		}
		m.stats.Add(statistics.QueueFullRejections, 1)
		return false
	}
	key := flowKeyFor(packet.frame)
	q := m.switchFlows[key]
	if q == nil {
		if m.switchFlows == nil {
			m.switchFlows = make(map[flowKey]*switchFlowQueue)
		}
		if n := len(m.switchQueuePool); n > 0 {
			q = m.switchQueuePool[n-1]
			m.switchQueuePool[n-1] = nil
			m.switchQueuePool = m.switchQueuePool[:n-1]
		} else {
			q = &switchFlowQueue{}
		}
		m.switchFlows[key] = q
		m.switchFlowOrder = append(m.switchFlowOrder, key)
	}
	if !packet.owned {
		packet.frame = m.copySwitchFrame(packet.frame)
	}
	if packet.metadata != nil {
		packet.queuedMetadata = *packet.metadata
		packet.metadata = nil
	}
	if len(q.packets) == cap(q.packets) {
		// Compact only when at least half the buffer is free. At an exhausted
		// tail this keeps the source and destination disjoint, so clearing
		// consumed references cannot erase the retained FIFO.
		if len(q.packets)+1 <= cap(q.buffer)/2 {
			packets := q.buffer[:len(q.packets)]
			copy(packets, q.packets)
			clear(q.packets)
			q.packets = packets
		} else {
			q.packets = slices.Grow(q.packets, len(q.packets)+2)
			q.buffer = q.packets[:0]
		}
	}
	q.packets = append(q.packets, packet)
	m.switchDepth++
	m.stats.Add(statistics.QueueAccepted, 1)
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
	if packet.metadata != nil {
		copy(match[208:240], packet.metadata[:])
	} else {
		copy(match[208:240], packet.queuedMetadata[:])
	}
	set(match[64:], "fte_match_set_misc", "source_port", uint64(packet.source))
	set(match[64:], "fte_match_set_misc", "source_sqn", uint64(packet.sqn))
	return match
}

func (m *Model) discardSFPackets(function uint16) {
	discard := func(packet switchPacket) bool {
		if packet.source == function {
			return true
		}
		match, admitted, err := m.ingressMatch(packet)
		if err != nil {
			if m.ResourceTrace != nil {
				m.ResourceTrace("mlx5 queue-cleanup warning: retaining packet with unresolved destination: %v", err)
			}
			return false
		}
		if !admitted {
			return false
		}
		hit, _, _, err := m.walkFlowResult(m.fdbRoot, match, nil)
		if err != nil {
			if m.ResourceTrace != nil {
				m.ResourceTrace("mlx5 queue-cleanup warning: retaining packet with unresolved destination: %v", err)
			}
			return false
		}
		if hit != nil && len(hit.branches) != 0 {
			return true
		}
		return hit != nil && hit.kind == 0 && hit.destination == uint32(function)
	}
	for _, key := range m.switchFlowOrder {
		q := m.switchFlows[key]
		if q == nil {
			continue
		}
		before := len(q.packets)
		q.packets = slices.DeleteFunc(q.packets, func(packet switchPacket) bool {
			if !discard(packet) {
				return false
			}
			m.releaseSwitchPacket(packet)
			return true
		})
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
			if q != nil && len(m.switchQueuePool) < limits.SoftwareQueueDepth {
				m.switchQueuePool = append(m.switchQueuePool, q)
			}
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
// forwardSwitch borrows packet for compatibility with direct callers.
func (m *Model) forwardSwitch(packet switchPacket) (bool, error) {
	packet.owned = false
	return m.forwardSwitchPacket(&packet)
}

// forwardSwitchConsume consumes exclusive packet storage on every return.
func (m *Model) forwardSwitchConsume(packet switchPacket) (bool, error) {
	defer func() { device.ReleasePacketConsume(packet.frame) }()
	return m.forwardSwitchPacket(&packet)
}

func (m *Model) forwardSwitchPacket(packet *switchPacket) (bool, error) {
	match, admitted, err := m.ingressMatch(*packet)
	if err != nil {
		m.tracePacketDrop(err)
		m.stats.Add(statistics.SwitchNoMatch, 1)
		return true, nil
	}
	if !admitted {
		m.stats.Add(statistics.SwitchNoMatch, 1)
		return true, nil
	}
	var state flowEvaluation
	evaluation := &state
	defer evaluation.discard()
	flow := flowPacket{frame: packet.frame, owned: packet.owned, registerB: packet.registerB, flowTag: packet.flowTag}
	hit, match, err := m.evaluateFlowPacketInto(m.fdbRoot, match, &flow, time.Now(), evaluation)
	if packet.owned && len(evaluation.frame) > 0 && &packet.frame[0] != &evaluation.frame[0] {
		device.ReleasePacketConsume(packet.frame)
		packet.frame = evaluation.frame
	}
	if err != nil {
		evaluation.commit()
		m.tracePacketDrop(err)
		m.stats.Add(statistics.SwitchNoMatch, 1)
		return true, nil
	}
	if hit != nil && len(hit.branches) != 0 {
		// Replication retains its own packet context; single-destination
		// forwarding keeps its context entirely on this call's stack.
		forkPacket := flow
		evaluation.packet = &forkPacket
		return m.forwardReplicas(*packet, hit, match, evaluation)
	}
	return m.deliverSwitchPacket(packet, hit, match, evaluation)
}

// deliverSwitch preserves the established single-path queue-full accounting.
func (m *Model) deliverSwitch(packet switchPacket, hit *flowEntry, match [512]byte, evaluation *flowEvaluation) (bool, error) {
	packet.owned = false // replicas/direct callers borrow their source buffer
	return m.deliverSwitchPacket(&packet, hit, match, evaluation)
}
func (m *Model) deliverSwitchPacket(packet *switchPacket, hit *flowEntry, match [512]byte, evaluation *flowEvaluation) (bool, error) {
	defer evaluation.discard()
	packet.frame = evaluation.frame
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
	if hit.kind == 2 {
		// HWS FDB_RX JUMP_TO_TIR is an explicit receive destination. It
		// bypasses the manager NIC root and retains the FDB's final C/B
		// metadata and edits (including for device-memory hairpin RQs).
		rqn, _ := m.resolveTIR(hit, match)
		rq := m.objects[resourceKey{0x908, rqn}]
		if rq == nil || get(rq.context, "rqc", "state") != 1 {
			m.stats.Add(statistics.RXNoQueue, 1)
			return true, nil
		}
		if _, err := m.dispatchReceive(rq, packet.frame, evaluation.flowTag, evaluation.registerB, match, packet.hairpinHops); err != nil {
			set(rq.context, "rqc", "state", 3)
			return true, err
		}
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
		if result := transmitSwitchConsume(m.link, packet); result != device.SendQueued {
			backpressured = true
			countTransmitDrop(m.stats, result)
			return true, nil
		}
		return true, nil
	case hit.destination == uint32(m.managerVport()):
		match = m.managerReceiveMatch(match)
		rqn, flowTag, registerB, received, rxMatch, err := m.steerPacketTagged(match, packet.frame, evaluation.registerB, evaluation.flowTag)
		if err != nil {
			m.tracePacketDrop(err)
			m.stats.Add(statistics.RXNoQueue, 1)
			return true, nil
		}
		rq := m.objects[resourceKey{0x908, rqn}]
		if rq == nil || get(rq.context, "rqc", "state") != 1 {
			m.stats.Add(statistics.RXNoQueue, 1)
			return true, nil
		}
		if _, err := m.dispatchReceive(rq, received, flowTag, registerB, rxMatch, packet.hairpinHops); err != nil {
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
			nextCounters := h.ports[hit.destination].counters.rx
			nextCounters.record(packet.frame)
			if result := transmitSwitchConsume(link, packet); result != device.SendQueued {
				backpressured = true
				countTransmitDrop(m.stats, result)
				return true, nil
			}
			h.ports[hit.destination].counters.rx = nextCounters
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
		if packet.owned {
			link.rx = append(link.rx, packet.frame)
			packet.frame = nil
		} else {
			link.rx = append(link.rx, bytes.Clone(packet.frame))
		}
		sf.model.stats.Add(statistics.QueueAccepted, 1)
		sf.model.stats.Queue(uint64(len(link.rx)))
		sf.model.schedule(packetWork{model: sf.model, kind: workReceive})
	}
	return true, nil
}

// Replication is bounded and synchronous: a delivered sibling is never replayed.
// The original prefix keeps its64-visit bound. All replicas together have
// another256 table visits and at most64 created branches, including nested forks.
// Prefix accounting commits once at the fork; siblings consume meter state in
// destination-list order. Output congestion drops only that branch, retaining
// the existing per-branch queue-full accounting policy. Prefix octets are the
// ingress size; each branch accounts the frame size at its own fork boundary.
func (m *Model) forwardReplicas(source switchPacket, hit *flowEntry, match [512]byte, evaluation *flowEvaluation) (bool, error) {
	type branch struct {
		table  uint32
		match  [512]byte
		packet flowPacket
	}
	budget := 256
	created := 0
	work := make([]branch, 0, 16)
	fork := func(hit *flowEntry, match [512]byte, evaluation *flowEvaluation) {
		evaluation.commit()
		// Reverse push preserves list order under the iterative depth-first walk.
		for i := len(hit.branches) - 1; i >= 0; i-- {
			if created == 64 {
				m.stats.Add(statistics.SwitchUnavailable, 1)
				continue
			}
			p := *evaluation.packet
			// A firmware FDB destination-list branch enters the receive
			// steering pipeline. Do not reuse the ingress SF TX direction.
			p.fdbRX = true
			p.frame = bytes.Clone(p.frame)
			p.owned = true
			p.budget = &budget
			work = append(work, branch{hit.branches[i], match, p})
			created++
		}
	}
	fork(hit, match, evaluation)
	for len(work) != 0 {
		last := len(work) - 1
		b := work[last]
		work = work[:last]
		if budget == 0 {
			m.stats.Add(statistics.SwitchUnavailable, uint64(len(work)+1))
			return true, nil
		}
		hit, match, evaluation, err := m.evaluateFlowPacket(b.table, b.match, &b.packet, time.Now())
		if err != nil {
			evaluation.commit()
			m.tracePacketDrop(err)
			m.stats.Add(statistics.SwitchNoMatch, 1)
			continue
		}
		if hit != nil && len(hit.branches) != 0 {
			fork(hit, match, evaluation)
			continue
		}
		if budget == 0 && hit == nil {
			m.stats.Add(statistics.SwitchUnavailable, 1)
		}
		if _, err := m.deliverSwitch(source, hit, match, evaluation); err != nil {
			return true, err
		}
	}
	return true, nil
}

// The queue owns this copy until forwarding has synchronously consumed it.
// Destinations that retain data take their own copy before returning.
func (m *Model) copySwitchFrame(frame []byte) []byte {
	var dst []byte
	if n := len(m.switchBuffers); n != 0 {
		dst = m.switchBuffers[n-1]
		m.switchBuffers[n-1] = nil
		m.switchBuffers = m.switchBuffers[:n-1]
	}
	if cap(dst) < len(frame) {
		dst = make([]byte, len(frame))
	} else {
		dst = dst[:len(frame)]
	}
	copy(dst, frame)
	return dst
}

func (m *Model) releaseSwitchFrame(frame []byte) {
	if cap(frame) == 0 || cap(frame) > limits.MaxFrame || len(m.switchBuffers) >= limits.SoftwareQueueDepth {
		return
	}
	m.switchBuffers = append(m.switchBuffers, frame[:0])
}

func (m *Model) releaseSwitchPacket(packet switchPacket) {
	if packet.owned {
		device.ReleasePacketConsume(packet.frame)
	} else {
		m.releaseSwitchFrame(packet.frame)
	}
}

// transmitSwitchConsume clears the sender's reference before handing ownership
// downstream. A legacy borrowed sink completes its copy before release.
func transmitSwitchConsume(link PacketLink, packet *switchPacket) device.SendResult {
	if !packet.owned {
		return transmitResult(link, packet.frame)
	}
	frame := packet.frame
	packet.frame = nil
	if sink, ok := link.(device.PacketConsumer); ok {
		return sink.TransmitConsume(frame)
	}
	result := transmitResult(link, frame)
	device.ReleasePacketConsume(frame)
	return result
}

func (l *sfPacketLink) TransmitConsume(frame []byte) device.SendResult {
	if len(frame) < 14 || len(frame) > limits.MaxFrame {
		device.ReleasePacketConsume(frame)
		return device.SendInvalid
	}
	if l.parent.enqueueSwitchConsume(l.function, 0, frame) {
		return device.SendQueued
	}
	return device.SendFull
}
