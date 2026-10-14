// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"errors"
	"slices"
	"time"

	"github.com/nvidia-dev/vmctl/devices/mlx5/internal/limits"
	"github.com/nvidia-dev/vmctl/devices/mlx5/internal/statistics"
	"github.com/nvidia-dev/vmctl/pkg/device"
)

type waitReason byte

const (
	waitNone waitReason = iota
	waitCompletion
	waitTransport
	waitLink
)

type workKind byte

const (
	workSend workKind = iota
	workReceive
	workSwitch
	workHostReceive
	workHairpin
)

// SFs share the PF dispatch/DMA owner. VFs have their own scheduler, even when
// their packet transport is shared: a PF callback must never perform VF DMA.
type packetWork struct {
	model *Model
	sq    *nicObject
	id    uint32
	kind  workKind
}

func (m *Model) dispatchOwner() *Model {
	if m.sf != nil {
		return m.parent
	}
	return m
}

func (m *Model) SetNotifier(notifier device.Notifier) { m.notifier = notifier }

func (m *Model) schedule(work packetWork) {
	owner := m.dispatchOwner()
	if owner.queued == nil {
		owner.queued = make(map[packetWork]bool)
	}
	if !owner.queued[work] {
		owner.queued[work] = true
		if len(owner.ready) == cap(owner.ready) {
			// Retain consumed slots instead of allocating as the FIFO advances.
			// Compact only with room for at least as many new items as live
			// ones, so copying remains amortized rather than per dequeue.
			if len(owner.ready)+1 <= cap(owner.readyBuffer)/2 {
				ready := owner.readyBuffer[:len(owner.ready)]
				copy(ready, owner.ready)
				clear(owner.ready) // The exhausted tail cannot overlap the new prefix.
				owner.ready = ready
			} else {
				owner.ready = slices.Grow(owner.ready, len(owner.ready)+2)
				owner.readyBuffer = owner.ready[:0]
			}
		}
		owner.ready = append(owner.ready, work)
	}
	if owner.notifier != nil && !owner.dispatching {
		owner.notifier.Notify()
	}
}

func (m *Model) ringSQ(uar, id uint32) {
	sq := m.objects[resourceKey{0x904, id}]
	if sq == nil {
		sq = m.objects[resourceKey{0x500, id}]
	}
	if sq == nil || !sq.sendRunnable() || get(sq.context[48:], "wq", "uar_page") != uint64(uar) {
		return
	}
	m.schedule(packetWork{model: m, sq: sq, id: id})
}

func (m *Model) cancelSQ(id uint32, sq *nicObject) {
	owner := m.dispatchOwner()
	work := packetWork{model: m, sq: sq, id: id}
	delete(owner.blocked, work)
	delete(owner.queued, work)
	owner.ready = slices.DeleteFunc(owner.ready, func(w packetWork) bool { return w == work })
}

func (m *Model) cancelPacketWork() {
	owner := m.dispatchOwner()
	owner.ready = slices.DeleteFunc(owner.ready, func(w packetWork) bool { return w.model == m })
	for work := range owner.queued {
		if work.model == m {
			delete(owner.queued, work)
		}
	}
	for work := range owner.blocked {
		if work.model == m {
			delete(owner.blocked, work)
		}
	}
}

func (m *Model) resumeCompletion(id uint32) {
	owner := m.dispatchOwner()
	for work, reason := range owner.blocked {
		if work.model == m && reason == waitCompletion && get(work.sq.context, "sqc", "cqn") == uint64(id) {
			delete(owner.blocked, work)
			m.schedule(work)
		}
	}
}

func (m *Model) resumeTransport() {
	owner := m.dispatchOwner()
	for work, reason := range owner.blocked {
		if reason == waitTransport {
			delete(owner.blocked, work)
			owner.schedule(work)
		}
	}
}

// HandleEvents services only announced queues and incoming packets. A single
// bounded budget covers the PF and its SFs; remaining ready work requests a
// continuation. A polling driver can release CQ space through guest RAM alone,
// so completion-blocked sends also receive a bounded retry notification.
func (m *Model) HandleEvents() error {
	owner := m.dispatchOwner()
	if owner.completionRetry != nil {
		owner.completionRetry.Stop()
		owner.completionRetry = nil
	}
	owner.dispatching = true
	defer func() {
		owner.dispatching = false
		if owner.notifier != nil {
			for _, reason := range owner.blocked {
				if reason == waitCompletion {
					// The timer only requests dispatch. All DMA and model state
					// access remain on the owning frontend's event thread.
					owner.completionRetry = time.AfterFunc(10*time.Millisecond, owner.notifier.Notify)
					break
				}
			}
		}
		if len(owner.ready) != 0 && owner.notifier != nil {
			owner.notifier.Notify()
		}
	}()
	for work, reason := range owner.blocked {
		if reason == waitCompletion || reason == waitTransport || reason == waitLink && work.model.linkUp() {
			delete(owner.blocked, work)
			owner.schedule(work)
		}
	}
	// A peer notification may announce this attachment's RX or restored TX
	// capacity. An empty RX check never reads guest memory or another SF.
	owner.schedule(packetWork{model: m, kind: workReceive})
	result := m.handleHostFunctions()
	if m.pendingPortChange {
		m.pendingPortChange = false
		result = errors.Join(result, m.notifyPortChange(m.portWasUp))
	}
	if m.pendingHostPolicy {
		m.pendingHostPolicy = false
		owner := m
		if m.parent != nil {
			owner = m.parent
		}
		result = errors.Join(result, owner.applyHostPolicy(m, m.function))
	}
	if m.preboot.active {
		m.cancelPacketWork()
		return errors.Join(result, m.handlePreboot())
	}
	if m.embedded && m.hostFunctions != nil && m.hostFunctions.gate && m.fdbRoot != 0 {
		for function, link := range m.hostFunctions.links {
			if link != nil && uint16(function) <= m.hostFunctions.count && m.hostFunctions.ports[function].enabled {
				owner.schedule(packetWork{model: m, id: uint32(function), kind: workHostReceive})
			}
		}
	}
	for budget := 0; budget < 64 && len(owner.ready) != 0; budget++ {
		work := owner.ready[0]
		owner.ready[0] = packetWork{}
		if len(owner.ready) == 1 {
			owner.ready = owner.ready[:0]
		} else {
			owner.ready = owner.ready[1:]
		}
		delete(owner.queued, work)
		delete(owner.blocked, work)
		if !work.model.initialized {
			continue
		}
		more, err := work.run()
		if err != nil {
			result = errors.Join(result, err)
		}
		if more {
			owner.schedule(work)
		}
	}
	return result
}

func (w packetWork) run() (bool, error) {
	m := w.model
	switch w.kind {
	case workHostReceive:
		if w.id > MaxVFs || m.hostFunctions == nil || m.hostFunctions.links[w.id] == nil {
			return false, nil
		}
		if m.switchDepth >= limits.SoftwareQueueDepth {
			if m.blocked == nil {
				m.blocked = make(map[packetWork]waitReason)
			}
			m.blocked[w] = waitTransport
			return false, nil
		}
		frame, ok := m.hostFunctions.links[w.id].TryReceive()
		if ok {
			m.hostFunctions.ports[w.id].counters.tx.record(frame)
			m.enqueueSwitchConsume(uint16(w.id), 0, frame)
		}
		return ok, nil
	case workHairpin:
		return m.processHairpin(w.id, w.sq), nil
	case workSend:
		kind := uint16(0x904)
		if w.sq.registrationOnly {
			kind = 0x500
		}
		if m.objects[resourceKey{kind, w.id}] != w.sq || !w.sq.sendRunnable() {
			return false, nil
		}
		progress, err := m.transmit(w.id, w.sq)
		if err != nil {
			set(w.sq.context, "sqc", "state", 3)
			return false, err
		}
		if !progress && w.sq.wait != waitNone {
			owner := m.dispatchOwner()
			if owner.blocked == nil {
				owner.blocked = make(map[packetWork]waitReason)
			}
			owner.blocked[w] = w.sq.wait
		}
		return progress, nil
	case workSwitch:
		// Round-robin across flow queues starting after the last one served,
		// trying each once: a destination that cannot take one flow's packet
		// right now must never block delivery to unrelated flows queued
		// behind it. forwardSwitch always reports every packet consumed now
		// (it drops and counts instead of holding), so in practice every
		// attempt below succeeds on the first flow tried; the loop and the
		// final blocked-fallback stay as defense in depth for any future
		// destination type that needs to hold instead of drop.
		var errs error
		for i := 0; i < len(m.switchFlowOrder); i++ {
			idx := (m.switchNextFlow + i) % len(m.switchFlowOrder)
			q := m.switchFlows[m.switchFlowOrder[idx]]
			if q == nil || len(q.packets) == 0 {
				continue
			}
			var consumed bool
			var err error
			if q.packets[0].owned {
				consumed, err = m.forwardSwitchConsume(q.packets[0])
			} else {
				consumed, err = m.forwardSwitch(q.packets[0])
			}
			errs = errors.Join(errs, err)
			if !consumed {
				continue
			}
			if !q.packets[0].owned {
				m.releaseSwitchFrame(q.packets[0].frame)
			}
			q.packets[0] = switchPacket{}
			if len(q.packets) == 1 {
				q.packets = q.packets[:0]
			} else {
				q.packets = q.packets[1:]
			}
			m.switchDepth--
			m.switchNextFlow = (idx + 1) % len(m.switchFlowOrder)
			if len(q.packets) == 0 {
				m.pruneEmptySwitchFlows()
			}
			m.stats.Queue(uint64(m.switchDepth)) // #nosec G115 -- switchDepth only ever moves by matched +1/-1 pairs bounded by SoftwareQueueDepth; never negative.
			m.resumeTransport()
			return m.switchDepth != 0, errs
		}
		if m.switchDepth != 0 {
			owner := m.dispatchOwner()
			if owner.blocked == nil {
				owner.blocked = make(map[packetWork]waitReason)
			}
			owner.blocked[w] = waitTransport
		}
		return false, errs
	default:
		if m.link == nil {
			return false, nil
		}
		frame, ok := m.link.TryReceive()
		if !ok {
			return false, nil
		}
		receivedFrame := frame
		defer func() { device.ReleasePacketConsume(receivedFrame) }()
		if !m.linkUp() {
			// Keep draining non-gated packet links while down, without DMA.
			m.stats.Add(statistics.RXLinkDownDrops, 1)
			return true, nil
		}
		if len(frame) < 14 || len(frame) > limits.MaxFrame {
			m.stats.Add(statistics.RXInvalidFrame, 1)
			return true, nil
		}
		if m.fdbRoot != 0 {
			owned := frame
			receivedFrame = nil
			if !m.enqueueSwitchConsume(0xffff, 0, owned) {
				m.stats.Add(statistics.SwitchIngressFull, 1)
			}
			return true, nil
		}
		rqn, flowTag, registerB, frame, match, err := m.steerPacket(packetMatch(frame), frame, 0)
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
		// Ingress from the external link cannot be un-received: a starved RQ
		// drops here immediately, matching real hardware's rx_out_of_buffer.
		if _, err := m.dispatchReceive(rq, frame, flowTag, registerB, match, 0); err != nil {
			set(rq.context, "rqc", "state", 3)
			return true, err
		}
		return true, nil
	}
}
