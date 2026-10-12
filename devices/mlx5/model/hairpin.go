// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"bytes"
	"encoding/binary"
	"github.com/nvidia-dev/vmctl/devices/mlx5/internal/limits"
	"github.com/nvidia-dev/vmctl/devices/mlx5/internal/statistics"
	"github.com/nvidia-dev/vmctl/pkg/device"
	"slices"
)

const (
	hairpinQueueLog   = 6  // Sublimit per SQ/RQ type; shares IDs with ordinary queues.
	hairpinDataLog    = 16 // Device-owned queued bytes, enforced before allocation.
	hairpinMinDataLog = 10
	hairpinPacketLog  = 10
	hairpinHopLimit   = 8
)

type hairpinPacket struct {
	flowTag   uint32
	frame     []byte
	match     [512]byte
	registerB uint32
	hops      byte
}

// OFED transobj.c creates hairpin queues without CQ, PAS or host doorbells,
// then binds SQ first and RQ second using RESET->READY peer fields.
func (m *Model) hairpinCommand(kind uint16, action int, layout string, uid uint16, id uint32, obj *nicObject, in, out []byte) bool {
	if kind != 0x904 && kind != 0x908 {
		return false
	}
	creating := action == 0 && len(in) >= 272 && get(in[32:], layout, "hairpin") == 1
	if !creating && (obj == nil || !obj.hairpin) {
		return false
	}
	if _, owned := m.steeringOwner(in); !owned || !m.sfSupported || m.switchID == 0 {
		m.resourceFailure(out, 3)
		return true
	}
	if action == 2 || action == 3 {
		if len(in) != 16 || !allZero(in[4:8]) || in[8] != 0 || !allZero(in[12:]) {
			m.resourceFailure(out, 3)
			return true
		}
		if action == 3 {
			copy(out[32:], obj.context)
			return true
		}
		if uid != 0 && uid != sharedSteeringUID {
			m.clearHairpin(kind, id, obj)
			delete(m.objects, resourceKey{kind, id})
			m.retireResource(resourceKey{kind, id}, uid, 1, 0)
			return true
		}
		if m.objectReferenced(kind, id) {
			m.resourceFailure(out, 6)
			return true
		}
		m.clearHairpin(kind, id, obj)
		delete(m.objects, resourceKey{kind, id})
		return true
	}
	if len(in) != 272 || !allZero(in[4:8]) || !allZero(in[12:32]) {
		m.resourceFailure(out, 3)
		return true
	}
	ctx := bytes.Clone(in[32:])
	clean := bytes.Clone(ctx)
	if creating {
		if !allZero(in[8:12]) {
			m.resourceFailure(out, 3)
			return true
		}
		set(clean, layout, "hairpin", 0)
		if kind == 0x904 {
			n := get(ctx, "sqc", "tis_lst_sz")
			if n > 1 {
				m.resourceFailure(out, 3)
				return true
			}
			if n == 1 {
				tis := m.objects[resourceKey{0x912, get32(ctx, "sqc", "tis_num_0")}]
				if tis == nil || tis.owner != uid {
					m.resourceFailure(out, 3)
					return true
				}
			}
			if n == 0 && get(ctx, "sqc", "tis_num_0") != 0 {
				m.resourceFailure(out, 3)
				return true
			}
			set(clean, "sqc", "tis_lst_sz", 0)
			set(clean, "sqc", "tis_num_0", 0)
		}
		// OFED devx_set_umem_valid sets both bits even for device-memory hairpins.
		flagsA, flagsB := get(clean[48:], "wq", "dbr_umem_valid"), get(clean[48:], "wq", "wq_umem_valid")
		if flagsA != flagsB {
			m.resourceFailure(out, 3)
			return true
		}
		set(clean[48:], "wq", "dbr_umem_valid", 0)
		set(clean[48:], "wq", "wq_umem_valid", 0)
		data, packets := get(ctx[48:], "wq", "log_hairpin_data_sz"), get(ctx[48:], "wq", "log_hairpin_num_packets")
		set(clean[48:], "wq", "log_hairpin_data_sz", 0)
		set(clean[48:], "wq", "log_hairpin_num_packets", 0)
		if !allZero(clean) || data < hairpinMinDataLog || data > hairpinDataLog || packets > hairpinPacketLog {
			m.resourceFailure(out, 3)
			return true
		}
		used := 0
		for k, q := range m.objects {
			if k.kind == kind && q.hairpin {
				used++
			}
		}
		for key, life := range m.resourceLife {
			if key.kind == kind && life.retired {
				used++
			}
		}
		if used >= 1<<hairpinQueueLog {
			m.resourceFailure(out, 0xf)
			return true
		}
		for next := uint32(1); next <= m.objectLimit(kind); next++ {
			k := resourceKey{kind, next}
			if m.objects[k] == nil && !m.retiredSlots[k] {
				m.objects[k] = &nicObject{owner: uid, context: ctx, hairpin: true}
				binary.BigEndian.PutUint32(out[8:], next)
				return true
			}
		}
		m.resourceFailure(out, 0xf)
		return true
	}
	old, state := uint64(in[8]>>4), get(ctx, layout, "state")
	if in[8]&0xf != 0 || get(obj.context, layout, "state") != old || !(old == 0 && state == 1 || old == 1 && (state == 0 || state == 3) || old == 3 && state == 0) {
		m.resourceFailure(out, 4)
		return true
	}
	peerName, peerKind := "hairpin_peer_rq", uint16(0x908)
	if kind == 0x908 {
		peerName, peerKind = "hairpin_peer_sq", 0x904
	}
	peerID := get32(ctx, layout, peerName)
	peerVHCA := get(ctx, layout, "hairpin_peer_vhca")
	set(clean, layout, "state", 0)
	set(clean, layout, peerName, 0)
	set(clean, layout, "hairpin_peer_vhca", 0)
	if !allZero(clean) {
		m.resourceFailure(out, 3)
		return true
	}
	if state == 1 {
		peer := m.objects[resourceKey{peerKind, peerID}]
		if peer == nil || !peer.hairpin || peer.owner != uid || peerVHCA != get(m.caps[:], "cmd_hca_cap", "vhca_id") {
			m.resourceFailure(out, 3)
			return true
		}
		peerLayout, reciprocal := "rqc", "hairpin_peer_sq"
		if peerKind == 0x904 {
			peerLayout, reciprocal = "sqc", "hairpin_peer_rq"
		}
		peerState := get(peer.context, peerLayout, "state")
		if peerState != 0 && (peerState != 1 || get32(peer.context, peerLayout, reciprocal) != id) {
			m.resourceFailure(out, 3)
			return true
		}
		// No other ready queue may acquire the same endpoint.
		for k, q := range m.objects {
			// Resetting one side does not revoke the other side's reference.
			// Require it to unpair before rebinding this endpoint elsewhere.
			if k.kind == peerKind && k.id != peerID && q.hairpin && get(q.context, peerLayout, "state") == 1 && get32(q.context, peerLayout, reciprocal) == id {
				m.resourceFailure(out, 6)
				return true
			}
			if k.kind == kind && k.id != id && q.hairpin && get(q.context, layout, "state") == 1 && get32(q.context, layout, peerName) == peerID {
				m.resourceFailure(out, 6)
				return true
			}
		}
	} else if peerID != 0 || peerVHCA != 0 {
		m.resourceFailure(out, 3)
		return true
	}
	if state != 1 {
		m.clearHairpin(kind, id, obj)
	}
	set(obj.context, layout, "state", state)
	set(obj.context, layout, peerName, uint64(peerID))
	set(obj.context, layout, "hairpin_peer_vhca", peerVHCA)
	return true
}
func (m *Model) clearHairpin(kind uint16, id uint32, obj *nicObject) {
	sq := obj
	sqn := id
	if kind == 0x908 {
		sqn = get32(obj.context, "rqc", "hairpin_peer_sq")
		sq = m.objects[resourceKey{0x904, sqn}]
		if sq != nil && get32(sq.context, "sqc", "hairpin_peer_rq") != id {
			return
		}
	}
	if sq == nil || !sq.hairpin {
		return
	}
	m.stats.Add(statistics.DiscardDrops, uint64(len(sq.hairpinPackets)))
	sq.hairpinPackets = nil
	sq.hairpinBytes = 0
	for _, q := range m.switchFlows {
		before := len(q.packets)
		q.packets = slices.DeleteFunc(q.packets, func(p switchPacket) bool {
			if p.hairpinHops == 0 || p.sqn != sqn || p.source != m.managerVport() {
				return false
			}
			m.releaseSwitchFrame(p.frame)
			return true
		})
		m.stats.Add(statistics.DiscardDrops, uint64(before-len(q.packets))) // #nosec G115 -- slices.DeleteFunc cannot increase the slice length, so the difference is nonnegative.
		m.switchDepth -= before - len(q.packets)
	}
	m.pruneEmptySwitchFlows()
	m.stats.Queue(uint64(m.switchDepth)) // #nosec G115 -- matched enqueue/dequeue accounting keeps switchDepth nonnegative, bounded by SoftwareQueueDepth.
	owner := m.dispatchOwner()
	work := packetWork{model: m, sq: sq, id: sqn, kind: workHairpin}
	delete(owner.queued, work)
	delete(owner.blocked, work)
	owner.ready = slices.DeleteFunc(owner.ready, func(w packetWork) bool { return w == work })
}
func (m *Model) hairpinPeer(rq *nicObject) (uint32, *nicObject) {
	if rq == nil || !rq.hairpin || get(rq.context, "rqc", "state") != 1 {
		return 0, nil
	}
	id := get32(rq.context, "rqc", "hairpin_peer_sq")
	sq := m.objects[resourceKey{0x904, id}]
	if sq == nil || !sq.hairpin || sq.owner != rq.owner || get(sq.context, "sqc", "state") != 1 {
		return 0, nil
	}
	peerRQ := m.objects[resourceKey{0x908, get32(sq.context, "sqc", "hairpin_peer_rq")}]
	if peerRQ != rq {
		return 0, nil
	}
	return id, sq
}
func (m *Model) dispatchReceive(rq *nicObject, frame []byte, tag, registerB uint32, match [512]byte, hops byte) (bool, error) {
	if !rq.hairpin {
		return m.receiveMetadata(rq, frame, tag, registerB)
	}
	id, sq := m.hairpinPeer(rq)
	if sq == nil || hops >= hairpinHopLimit || len(frame) < 14 || len(frame) > limits.MaxFrame {
		m.stats.Add(statistics.RXNoQueue, 1)
		return true, nil
	}
	maxPackets := 1 << min(get(rq.context[48:], "wq", "log_hairpin_num_packets"), get(sq.context[48:], "wq", "log_hairpin_num_packets"))
	maxBytes := 1 << min(get(rq.context[48:], "wq", "log_hairpin_data_sz"), get(sq.context[48:], "wq", "log_hairpin_data_sz"))
	if len(sq.hairpinPackets) >= maxPackets || len(frame) > maxBytes-sq.hairpinBytes {
		m.stats.Add(statistics.QueueFullDrops, 1)
		return true, nil
	}
	sq.hairpinPackets = append(sq.hairpinPackets, hairpinPacket{frame: bytes.Clone(frame), match: match, registerB: registerB, flowTag: tag, hops: hops + 1})
	sq.hairpinBytes += len(frame)
	m.schedule(packetWork{model: m, sq: sq, id: id, kind: workHairpin})
	return true, nil
}
func (m *Model) processHairpin(id uint32, sq *nicObject) bool {
	if m.objects[resourceKey{0x904, id}] != sq || !sq.hairpin || len(sq.hairpinPackets) == 0 {
		return false
	}
	p := sq.hairpinPackets[0]
	sq.hairpinPackets[0] = hairpinPacket{}
	sq.hairpinPackets = sq.hairpinPackets[1:]
	sq.hairpinBytes -= len(p.frame)
	rq := m.objects[resourceKey{0x908, get32(sq.context, "sqc", "hairpin_peer_rq")}]
	if _, peer := m.hairpinPeer(rq); peer != sq {
		m.stats.Add(statistics.SwitchUnavailable, 1)
		return true
	}
	set(p.match[64:], "fte_match_set_misc", "source_sqn", uint64(id))
	set(p.match[64:], "fte_match_set_misc", "source_port", uint64(m.managerVport()))
	// DPDK flow_hairpin_split matches the full32 RX REG_B value in
	// peer TX REG_A. Keep B, C registers and the independent tag intact.
	frame, evaluation, keep, err := m.steerTransmitRegisters(p.frame, p.match, p.registerB, p.registerB, p.flowTag)
	if err != nil {
		m.tracePacketDrop(err)
		m.stats.Add(statistics.SwitchUnavailable, 1)
		return true
	}
	if !keep {
		return true
	}
	accepted := false
	result := device.SendFull
	if m.fdbRoot != 0 {
		accepted = m.enqueueSwitchPacket(switchPacket{source: m.managerVport(), sqn: id, frame: frame, metadata: &evaluation.metadata, registerB: evaluation.registerB, flowTag: evaluation.flowTag, hairpinHops: p.hops})
	} else if m.linkUp() {
		result = transmitResult(m.link, frame)
		accepted = result == device.SendQueued
	}
	if accepted {
		evaluation.commit()
	} else {
		countTransmitDrop(m.stats, result)
	}
	return true
}
