// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/binary"
	"math/bits"

	"github.com/nvidia-dev/vmctl/devices/mlx5/internal/statistics"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
)

const MSIXVectors = 228

type eventQueue struct {
	context            [64]byte
	pages              []uint64
	pageShift, logSize uint
	uar                uint32
	vector             uint
	mask               [4]uint64
	producer, consumer uint32
	armed              bool
}

func (m *Model) resetResources() {
	m.stats.Add(statistics.ResetDrops, uint64(m.switchDepth)) // #nosec G115 -- Matched enqueue/dequeue accounting keeps switchDepth nonnegative and bounded by SoftwareQueueDepth.
	for _, obj := range m.objects {
		m.stats.Add(statistics.ResetDrops, uint64(len(obj.hairpinPackets)))
		if len(obj.pending) > obj.sent {
			m.stats.Add(statistics.ResetDrops, uint64(len(obj.pending)-obj.sent)) // #nosec G115 -- sent is a nonnegative slice cursor; the enclosing guard makes this difference positive.
		}
	}

	m.packetDMA = new(packetDMAScratch)
	m.receiveVLAN = nil
	m.preboot = prebootState{}
	m.givenPages = nil
	m.counters = ethernetCounters{}
	m.vportCounterBase = ethernetCounters{}
	m.caps = m.maximumCaps()
	m.initPort()
	m.resources = make(map[resourceKey]bool)
	m.resourceOwners = make(map[resourceKey]uint16)
	m.qCounters = make(map[uint32]bool)
	m.qCounterOutOfBuffer = make(map[uint32]uint64)
	m.eqs = make(map[byte]*eventQueue)
	m.tables = make(map[uint32]*flowTable)
	m.modifyHeaders = make(map[uint32]*modifyHeader)
	m.hwsLeaves = make(map[resourceKey]*hwsLeaf)
	m.activeRQT = nil
	m.activeSTCUsage = nil
	m.resourceLife = make(map[resourceKey]*resourceLifetime)
	m.retiredSlots = make(map[resourceKey]bool)
	m.ingressRoots = make(map[uint16]uint32)
	m.managerC0Pass = false
	m.meters = make(map[uint32]*meterObject)
	m.flowCounters = make(map[uint32]*flowCounter)
	m.rootTable, m.fdbRoot, m.txRoot = 0, 0, 0
	// Reset consumes queued packets and releases frontend-local caches.
	for _, q := range m.switchFlows {
		for _, p := range q.packets {
			m.releaseSwitchPacket(p)
		}
	}
	m.switchQueuePool = nil
	m.switchBuffers = nil
	m.switchFlows, m.switchFlowOrder, m.switchNextFlow, m.switchDepth = nil, nil, 0, 0
	if m.sf == nil {
		m.stats.Queue(0)
	}
	m.stats.Add(statistics.Resets, 1)
	m.cancelPacketWork()
	m.mkeys = make(map[uint32][]byte)
	m.mkeyPages = make(map[uint32][]uint64)
	m.registeredKeys = make(map[uint32]*registeredKey)
	m.cqs = make(map[uint32]*completionQueue)
	m.objects = make(map[resourceKey]*nicObject)
	m.nextNICIDs = make(map[uint16]uint32)
	m.pending = 0
	m.pendingHigh = [3]uint64{}
	m.pendingSFs = 0
	m.userContexts = make(map[uint16]bool)
	m.userMemory = make(map[uint32]*userMemory)
	m.hostEndian = 0
}

// MSIXPending transfers interrupt requests to the frontend on its owning thread.
func (m *Model) MSIXPending() uint64 { return m.MSIXPendingWord(0) }
func (m *Model) MSIXPendingWord(word uint32) uint64 {
	if word >= 4 {
		return 0
	}
	// Notifications identify dirty SFs. Collect all four words together so
	// idle BAR accesses never scan the full SF array, and high-word reads
	// do not repeat work already done for the low word.
	for m.pendingSFs != 0 {
		slot := bits.TrailingZeros64(m.pendingSFs)
		m.pendingSFs &^= uint64(1) << slot
		child := m.sfs[slot].model
		if child == nil {
			continue
		}
		m.pending |= child.pending
		child.pending = 0
		for i := range m.pendingHigh {
			m.pendingHigh[i] |= child.pendingHigh[i]
			child.pendingHigh[i] = 0
		}
	}
	if word == 0 {
		pending := m.pending
		m.pending = 0
		return pending
	}
	pending := m.pendingHigh[word-1]
	m.pendingHigh[word-1] = 0
	return pending
}

func (m *Model) eqCommand(op uint16, in, out []byte) error {
	if op != 0x301 {
		id := in[11]
		eq := m.eqs[id]
		if eq == nil {
			m.resourceFailure(out, 5)
			return nil
		}
		if op == 0x302 {
			for _, cq := range m.cqs {
				if get(cq.context[:], "cqc", "c_eqn_or_apu_element") == uint64(id) {
					m.resourceFailure(out, 6)
					return nil
				}
			}
			delete(m.eqs, id)
			return nil
		}
		copy(out[16:80], eq.context[:])
		set(out[16:80], "eqc", "consumer_counter", uint64(eq.consumer&0xffffff))
		set(out[16:80], "eqc", "producer_counter", uint64(eq.producer&0xffffff))
		return nil
	}
	ctx := in[16:80]
	eq := &eventQueue{logSize: uint(get(ctx, "eqc", "log_eq_size")), pageShift: uint(12 + get(ctx, "eqc", "log_page_size")), uar: get32(ctx, "eqc", "uar_page"), vector: uint(get(ctx, "eqc", "intr"))}
	if eq.logSize < 1 || eq.logSize > 15 || eq.pageShift > 30 || eq.vector >= MSIXVectors || !m.resources[resourceKey{0x802, eq.uar}] || get(ctx, "eqc", "page_offset") != 0 || get(ctx, "eqc", "consumer_counter") != 0 || get(ctx, "eqc", "producer_counter") != 0 {
		m.resourceFailure(out, 3)
		return nil
	}
	count := max(1, (uint64(64)<<eq.logSize)>>eq.pageShift)
	if uint64(len(in)) != 272+count*8 {
		m.resourceFailure(out, 0x50)
		return nil
	}
	eq.pages = make([]uint64, count)
	for i := range eq.pages {
		address := binary.BigEndian.Uint64(in[272+i*8:])
		if address == 0 || address&((1<<eq.pageShift)-1) != 0 || address > ^uint64(0)-(1<<eq.pageShift)+1 {
			m.resourceFailure(out, 3)
			return nil
		}
		eq.pages[i] = address
	}
	for i := range eq.mask {
		eq.mask[i] = binary.BigEndian.Uint64(in[88+i*8:])
	}
	copy(eq.context[:], ctx)
	for index := 1; index <= MSIXVectors; index++ {
		id := byte(index)
		if m.eqs[id] == nil {
			m.eqs[id] = eq
			out[11] = id
			return nil
		}
	}
	m.resourceFailure(out, 0xf)
	return nil
}

func (m *Model) armEQ(uar uint32, word uint32, arm bool) {
	eq := m.eqs[byte(word>>24)]
	if eq == nil || eq.uar != uar {
		return
	}
	next := word & 0xffffff
	consumed := (next - (eq.consumer & 0xffffff)) & 0xffffff
	if consumed > eq.producer-eq.consumer {
		return
	}
	eq.consumer += consumed
	eq.armed = arm
	m.notifyEQ(eq)
}

func (m *Model) notifyEQ(eq *eventQueue) {
	if eq.armed && eq.producer != eq.consumer {
		if eq.vector < 64 {
			m.pending |= uint64(1) << eq.vector
		} else {
			m.pendingHigh[eq.vector/64-1] |= uint64(1) << (eq.vector % 64)
		}
		if m.sf != nil {
			m.parent.pendingSFs |= uint64(1) << (m.function - SFBaseID)
		}
		eq.armed = false
	}
}

func (m *Model) postEvent(kind byte, data [32]byte) error {
	return m.postEventSubtype(kind, 0, data)
}

func (m *Model) postEventSubtype(kind, subtype byte, data [32]byte) error {
	for index := 1; index <= MSIXVectors; index++ {
		id := byte(index)
		eq := m.eqs[id]
		if eq == nil || eq.mask[int(kind)/64]&(uint64(1)<<(kind%64)) == 0 {
			continue
		}
		if err := m.emitEvent(eq, kind, subtype, data); err != nil {
			return err
		}
	}
	return nil
}

func (m *Model) emitEvent(eq *eventQueue, kind, subtype byte, data [32]byte) error {
	if eq.producer-eq.consumer >= uint32(1)<<eq.logSize {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "mlx5 event queue is full"}
	}
	m.packetDMA.event = [64]byte{}
	event := m.packetDMA.event[:]
	event[1], event[3] = kind, subtype
	copy(event[32:], data[:])
	event[63] = byte((eq.producer >> eq.logSize) & 1)
	offset := uint64(eq.producer&((1<<eq.logSize)-1)) * 64
	address := eq.pages[offset>>eq.pageShift] + (offset & ((1 << eq.pageShift) - 1))
	if err := m.memory.Write(address, event[:63]); err != nil {
		return dmaFailure("write event payload", err)
	}
	if err := m.memory.Write(address+63, event[63:]); err != nil {
		return dmaFailure("release event ownership", err)
	}
	eq.producer++
	m.notifyEQ(eq)
	return nil
}
