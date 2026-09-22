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
	if (cq.producer-ci)&0xffffff > uint32(1)<<cq.ring.logSize {
		return nil
	}
	cq.armConsumer = ci
	cq.armed = true
	m.resumeCompletion(id)
	return m.notifyCQ(id, cq)
}

func (m *Model) notifyCQ(id uint32, cq *completionQueue) error {
	if !cq.armed || cq.producer&0xffffff == cq.armConsumer {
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
	if err := m.memory.Read(get(cq.context[:], "cqc", "dbr_addr"), db[:]); err != nil {
		return false, dmaFailure("read completion consumer", err)
	}
	ci := binary.BigEndian.Uint32(db[:]) & 0xffffff
	return (cq.producer-ci)&0xffffff < uint32(1)<<cq.ring.logSize, nil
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
