// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import "encoding/binary"

func (m *Model) armCQ(uar uint32, doorbell [8]byte) error {
	id := binary.BigEndian.Uint32(doorbell[4:]) & 0xffffff
	cq := m.cqs[id]
	if cq == nil || get(cq.context[:], "cqc", "uar_page") != uint64(uar) {
		return nil
	}
	ci := binary.BigEndian.Uint32(doorbell[:]) & 0xffffff
	if cq.pending(ci) > uint32(1)<<cq.ring.logSize {
		return nil
	}
	cq.armConsumer = ci
	cq.armed = true
	m.resumeCompletion(id)
	return m.notifyCQ(id, cq)
}

func (m *Model) notifyCQ(id uint32, cq *completionQueue) error {
	if !cq.armed || cq.pending(cq.armConsumer) == 0 {
		return nil
	}
	eq := m.eqs[byte(get32(cq.context[:], "cqc", "c_eqn_or_apu_element")&0xff)]
	if eq == nil {
		return nil
	}
	var data [32]byte
	binary.BigEndian.PutUint32(data[24:28], id)
	if err := m.emitEvent(eq, 0, 0, data); err != nil {
		return err
	}
	cq.armed = false
	return nil
}

func (m *Model) cqAvailable(id uint32) (bool, error) {
	cq := m.cqs[id]
	if cq == nil {
		return false, nil
	}
	var db [4]byte
	if err := m.memory.Read(cq.doorbell, db[:]); err != nil {
		return false, dmaFailure("read completion consumer", err)
	}
	ci := binary.BigEndian.Uint32(db[:]) & 0xffffff
	return cq.pending(ci) < uint32(1)<<cq.ring.logSize, nil
}

func (m *Model) completePacket(id uint32, event [64]byte) error {
	cq := m.cqs[id]
	event[63] = event[63]&0xf0 | byte((cq.producer>>cq.ring.logSize)&1)
	offset := (uint64(cq.producer&((1<<cq.ring.logSize)-1)) << cq.ring.logStride) + (1 << cq.ring.logStride) - 64
	if err := m.ringTransfer(cq.ring, offset, event[:63], true); err != nil {
		return err
	}
	if err := m.ringTransfer(cq.ring, offset+63, event[63:], true); err != nil {
		return err
	}
	cq.producer++
	return m.notifyCQ(id, cq)
}

// pending compares the low 16 counter bits shared by DPDK's uint16 CQ
// consumer and Linux's 24-bit consumer. Both ring constructors limit CQs to
// 2^15 entries, so a 16-bit distance preserves the full/empty distinction
// across either consumer rollover. The producer remains full width for CQE
// ownership and firmware queries.
func (cq *completionQueue) pending(consumer uint32) uint32 {
	return uint32(uint16(cq.producer - consumer))
}
