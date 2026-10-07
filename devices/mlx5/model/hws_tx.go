// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

// NIC_TX runs once per SEND/TSO-produced frame, before existing e-switch/link
// routing. Preserve the evaluated frame and counter transaction on its SQ so
// transport retries cannot apply edits or account the packet twice.
func (m *Model) steerTransmit(frames [][]byte) ([][]byte, []*flowEvaluation) {
	return m.steerTransmitWithRegisterA(frames, 0)
}

func (m *Model) steerTransmitWithRegisterA(frames [][]byte, registerA uint32) ([][]byte, []*flowEvaluation) {
	if m.txRoot == 0 {
		return frames, nil
	}
	kept := make([][]byte, 0, len(frames))
	evaluations := make([]*flowEvaluation, 0, len(frames))
	for _, frame := range frames {
		out, evaluation, keep, err := m.steerTransmitRegisters(frame, packetMatch(frame), registerA, 0, 0)
		if err != nil {
			m.tracePacketDrop(err)
			continue
		}
		if !keep {
			continue
		}
		kept = append(kept, out)
		evaluations = append(evaluations, evaluation)
	}
	return kept, evaluations
}

func (m *Model) steerTransmitRegisters(frame []byte, match [512]byte, registerA, registerB, flowTag uint32) ([]byte, *flowEvaluation, bool, error) {
	packet := &flowPacket{frame: frame, registerA: registerA, registerB: registerB, flowTag: flowTag}
	evaluation := &flowEvaluation{octets: uint64(len(frame))}
	if m.txRoot != 0 {
		hit, updated, end, err := m.walkPacketFlowResult(m.txRoot, match, func(entry *flowEntry, _ *[512]byte) {
			if counter := m.flowCounters[entry.counter]; counter != nil {
				evaluation.counters = append(evaluation.counters, counter)
			}
		}, packet)
		if err != nil {
			evaluation.commit()
			return nil, evaluation, false, err
		}
		match = updated
		if end != flowMiss && (end != flowHit || hit.action&1 == 0) {
			evaluation.commit()
			return nil, evaluation, false, nil
		}
	}
	copy(evaluation.metadata[:], match[208:240])
	evaluation.registerB = packet.registerB
	evaluation.flowTag = packet.flowTag
	return packet.frame, evaluation, true, nil
}
