// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/binary"
	"time"
)

type meterAction struct {
	id              uint32
	colorMask       uint32
	index, register byte
}

// Evaluating a route is speculative until its destination accepts the packet.
// Keep credits and counters in a transaction so transport retries and teardown
// lookups cannot consume another token or count the same packet twice.
type flowEvaluation struct {
	now          time.Time
	packet       *flowPacket
	flowTag      uint32
	frame        []byte
	meters       map[*meterObject][2]meterCredit
	firstCounter *flowCounter // common single-counter transaction needs no slice allocation
	counters     []*flowCounter
	octets       uint64
	metadata     [32]byte
	registerB    uint32
}

// discard releases reservations without charging speculative packet work.
// Callers must finish each evaluation with commit or discard, including errors.
func (e *flowEvaluation) discard() {
	for meter := range e.meters {
		meter.mu.Unlock()
	}
	e.meters = nil
	e.firstCounter = nil
	e.counters = nil
}

func (e *flowEvaluation) commit() {
	if counter := e.firstCounter; counter != nil {
		counter.packets++
		counter.octets += e.octets
	}
	for meter, credits := range e.meters {
		meter.credit = credits
		meter.mu.Unlock()
	}
	e.meters = nil
	for _, counter := range e.counters {
		counter.packets++
		counter.octets += e.octets
	}
	e.firstCounter = nil
	e.counters = nil
}

func (m *Model) parseMeterAction(ctx []byte) (*meterAction, bool) {
	slots := ctx[576:608]
	if !allZero(slots[8:]) {
		return nil, false
	}
	first := binary.BigEndian.Uint32(slots[:4])
	control := binary.BigEndian.Uint32(slots[4:8])
	id := first & 0xffffff
	if first&0xff000000 != 0x80000000 || m.meters[id] == nil || m.meters[id].owner != 0 || control&0x0ffffffe != 0x02000004 || control>>28 > 7 {
		return nil, false
	}
	return &meterAction{id: id, index: byte(control & 1), register: byte(control >> 28)}, true
}

func (m *Model) evaluateFlow(table uint32, match [512]byte, frame []byte, now time.Time) (*flowEntry, [512]byte, *flowEvaluation, error) {
	return m.evaluateFlowWithRegisterB(table, match, frame, now, 0)
}
func (m *Model) evaluateFlowWithRegisterB(table uint32, match [512]byte, frame []byte, now time.Time, registerB uint32) (*flowEntry, [512]byte, *flowEvaluation, error) {
	return m.evaluateFlowTagged(table, match, frame, now, registerB, 0)
}
func (m *Model) evaluateFlowTagged(table uint32, match [512]byte, frame []byte, now time.Time, registerB, flowTag uint32) (*flowEntry, [512]byte, *flowEvaluation, error) {
	return m.evaluateFlowPacket(table, match, &flowPacket{frame: frame, registerB: registerB, flowTag: flowTag}, now)
}

func (m *Model) evaluateFlowPacket(table uint32, match [512]byte, packet *flowPacket, now time.Time) (*flowEntry, [512]byte, *flowEvaluation, error) {
	evaluation := &flowEvaluation{}
	hit, match, err := m.evaluateFlowPacketInto(table, match, packet, now, evaluation)
	evaluation.packet = packet
	return hit, match, evaluation, err
}

// evaluateFlowPacketInto keeps synchronous forwarding state with its caller.
// The existing pointer-returning API remains available to retained transactions.
func (m *Model) evaluateFlowPacketInto(table uint32, match [512]byte, packet *flowPacket, now time.Time, evaluation *flowEvaluation) (*flowEntry, [512]byte, error) {
	*evaluation = flowEvaluation{octets: uint64(len(packet.frame)), now: now}
	effects := flowWalkEffects{evaluation: evaluation, applyMeters: true}
	hit, match, _, err := m.walkPacketFlowResult(table, match, &effects, packet)
	evaluation.frame = packet.frame
	evaluation.registerB = packet.registerB
	evaluation.flowTag = packet.flowTag
	return hit, match, err
}

// flowWalkEffects keeps rule accounting concrete so the compiler can prove
// that apply never retains the walker's match buffer. Credits and counters
// remain speculative until commit. The first access reserves the whole meter;
// repeated actions on either slot reuse that reservation. The family callback
// guard must still serialize multi-object walks and model resource lifetimes;
// object locks alone do not make the steering graph safe for concurrent walks.
type flowWalkEffects struct {
	evaluation  *flowEvaluation
	applyMeters bool
}

func (e *flowWalkEffects) apply(m *Model, entry *flowEntry, match *[512]byte) {
	if action := entry.meter; e.applyMeters && action != nil {
		object := m.meters[action.id]
		color := uint64(0)
		if object != nil {
			credits, exists := e.evaluation.meters[object]
			if !exists {
				object.mu.Lock()
				credits = object.credit
			}
			parameters := object.data[int(action.index)*32 : int(action.index+1)*32]
			if parameters[0]&0x80 == 0 {
				color = 2
				// A disabled slot has no tentative state to publish. Preserve any
				// reservation already held for the object's other slot.
				if !exists {
					object.mu.Unlock()
				}
			} else {
				next, green := credits[action.index].consume(parameters, 128, e.evaluation.now)
				credits[action.index] = next
				if e.evaluation.meters == nil {
					e.evaluation.meters = make(map[*meterObject][2]meterCredit)
				}
				e.evaluation.meters[object] = credits
				if green {
					color = 2
				}
			}
		}
		offset := 192 + 16 + 4*(7-int(action.register))
		value := binary.BigEndian.Uint32(match[offset : offset+4])
		mask := action.colorMask
		if mask == 0 {
			mask = 3
		} // Existing kernel rule contract.
		binary.BigEndian.PutUint32(match[offset:offset+4], value&^mask|uint32(color))
	}
	if counter := m.flowCounters[entry.counter]; counter != nil {
		if e.evaluation.firstCounter == nil {
			e.evaluation.firstCounter = counter
		} else {
			e.evaluation.counters = append(e.evaluation.counters, counter)
		}
	}
}
