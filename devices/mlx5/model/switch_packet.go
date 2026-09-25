// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"slices"

	"github.com/nvidia-dev/vmctl/devices/mlx5/internal/limits"
	"github.com/nvidia-dev/vmctl/devices/mlx5/internal/statistics"
)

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
	if len(m.switchPackets) >= limits.SoftwareQueueDepth {
		m.stats.Add(statistics.QueueFullRejections, 1)
		return false
	}
	m.switchPackets = append(m.switchPackets, switchPacket{source, sqn, bytes.Clone(frame)})
	m.stats.Queue(uint64(len(m.switchPackets)))
	m.schedule(packetWork{model: m, kind: workSwitch})
	return true
}

func (m *Model) validFlowMask(mask []byte) bool {
	if !m.sfSupported {
		return validMatchMask(mask)
	}
	copyMask := bytes.Clone(mask)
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
	m.switchPackets = slices.DeleteFunc(m.switchPackets, func(packet switchPacket) bool {
		if packet.source == function {
			return true
		}
		hit := m.lookupFlow(m.fdbRoot, switchMatch(packet))
		return hit != nil && hit.kind == 0 && hit.destination == uint32(function)
	})
	m.stats.Queue(uint64(len(m.switchPackets)))
}

func (m *Model) forwardSwitch(packet switchPacket) (bool, error) {
	match := switchMatch(packet)
	hit := m.lookupFlow(m.fdbRoot, match)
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
		return m.link.TryTransmit(packet.frame), nil
	case hit.destination == uint32(m.managerVport()):
		rqn, flowTag := m.steerMatch(match)
		rq := m.objects[resourceKey{0x908, rqn}]
		if rq == nil || get(rq.context, "rqc", "state") != 1 {
			m.stats.Add(statistics.RXNoQueue, 1)
			return true, nil
		}
		consumed, err := m.receive(rq, packet.frame, flowTag)
		if err != nil {
			set(rq.context, "rqc", "state", 3)
			return true, err
		}
		return consumed, nil
	default:
		if m.embedded && m.hostFunctions != nil && hit.destination <= uint32(m.hostFunctions.total) {
			h := m.hostFunctions
			link := h.links[hit.destination]
			if hit.destination > uint32(h.count) || link == nil || !h.gate || !h.ports[hit.destination].enabled || h.ports[hit.destination].port.vportAdmin == 0 {
				m.stats.Add(statistics.SwitchUnavailable, 1)
				return true, nil
			}
			if !link.TryTransmit(packet.frame) {
				return false, nil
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
			sf.model.stats.Add(statistics.QueueFullRejections, 1)
			return false, nil
		}
		link.rx = append(link.rx, bytes.Clone(packet.frame))
		sf.model.stats.Queue(uint64(len(link.rx)))
		sf.model.schedule(packetWork{model: sf.model, kind: workReceive})
	}
	return true, nil
}
