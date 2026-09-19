// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/binary"
	"errors"
)

// PacketLink connects a function to the DPU server. False applies backpressure;
// implementations copy queued data and never block the frontend callback.
type PacketLink interface {
	TryTransmit([]byte) bool
	TryReceive() ([]byte, bool)
}

func (m *Model) SetPacketLink(link PacketLink) { m.link = link }

// PollPackets executes at most 32 TX WQEs and 32 received frames per callback.
// A DMA failure puts the affected work queue into error before returning it.
func (m *Model) PollPackets() error {
	if !m.initialized {
		return nil
	}
	var result error
	budget := 32
	for id := uint32(1); id <= 64 && budget > 0; id++ {
		sq := m.objects[resourceKey{0x904, id}]
		if sq == nil || get(sq.context, "sqc", "state") != 1 {
			continue
		}
		for budget > 0 {
			budget--
			progress, err := m.transmit(id, sq)
			if err != nil {
				set(sq.context, "sqc", "state", 3)
				result = errors.Join(result, err)
				break
			}
			if !progress {
				break
			}
		}
	}
	if !m.linkUp() {
		return result
	}
	for range 32 {
		frame, ok := m.link.TryReceive()
		if !ok {
			break
		}
		if len(frame) < 14 || len(frame) > 1522 {
			continue
		}
		// Receive steering supplies a queue only after a programmed rule matches.
		rqn := m.steer(frame)
		rq := m.objects[resourceKey{0x908, rqn}]
		if rq == nil || get(rq.context, "rqc", "state") != 1 {
			continue
		}
		if err := m.receive(rqn, rq, frame); err != nil {
			set(rq.context, "rqc", "state", 3)
			result = errors.Join(result, err)
		}
	}
	return result
}

func (m *Model) transmit(id uint32, sq *nicObject) (bool, error) {
	wq := sq.context[48:]
	var producer [4]byte
	if err := m.memory.Read(get(wq, "wq", "dbr_addr")+4, producer[:]); err != nil {
		return false, dmaFailure("read send producer", err)
	}
	pc := binary.BigEndian.Uint32(producer[:]) & 0xffff
	pending := (pc - (sq.consumer & 0xffff)) & 0xffff
	if pending == 0 {
		return false, nil
	}
	if pending > uint32(1)<<sq.ring.logSize {
		set(sq.context, "sqc", "state", 3)
		return false, nil
	}
	cqn := get32(sq.context, "sqc", "cqn")
	available, err := m.cqAvailable(cqn)
	if err != nil || !available {
		return false, err
	}
	var ctrl [16]byte
	if err := m.ringTransfer(sq.ring, uint64(sq.consumer)*64, ctrl[:], false); err != nil {
		return false, err
	}
	opcode := ctrl[3]
	// Internal NOPs bootstrap mlx5e receive polling before it raises the
	// port. Complete them without carrier while retaining packet backpressure.
	if opcode != 0 && !m.linkUp() {
		return false, nil
	}
	ds := int(ctrl[7] & 63)
	blocks := uint32((ds + 3) / 4)
	valid := ds > 0 && blocks <= pending && binary.BigEndian.Uint32(ctrl[4:8])>>8 == id && uint32(binary.BigEndian.Uint16(ctrl[1:3])) == sq.consumer&0xffff
	if sq.pending == nil && valid && opcode != 0 {
		wqe := make([]byte, ds*16)
		if err := m.ringTransfer(sq.ring, uint64(sq.consumer)*64, wqe, false); err != nil {
			return false, err
		}
		var frames [][]byte
		frames, valid, err = m.sendFrames(sq, wqe)
		if err != nil {
			return false, err
		}
		if valid {
			sq.pending = frames
			sq.sent = 0
		}
	}
	if !valid || opcode != 0 && opcode != 0x0a && opcode != 0x0e {
		var event [64]byte
		event[63] = 0xd0
		event[55] = 2
		binary.BigEndian.PutUint32(event[56:60], uint32(opcode)<<24|id)
		binary.BigEndian.PutUint16(event[60:62], uint16(sq.consumer&0xffff))
		set(sq.context, "sqc", "state", 3)
		return false, m.completePacket(cqn, event)
	}
	for sq.sent < len(sq.pending) {
		if !m.link.TryTransmit(sq.pending[sq.sent]) {
			return false, nil
		}
		sq.sent++
	}
	sq.pending = nil
	sq.sent = 0
	counter := sq.consumer
	sq.consumer += blocks
	if ctrl[11]&0xc != 0 {
		var event [64]byte
		binary.BigEndian.PutUint32(event[56:60], uint32(opcode)<<24|id)
		binary.BigEndian.PutUint16(event[60:62], uint16(counter&0xffff))
		if err := m.completePacket(cqn, event); err != nil {
			return false, err
		}
	}
	return true, nil
}

func (m *Model) sendFrames(sq *nicObject, wqe []byte) ([][]byte, bool, error) {
	if len(wqe) < 32 {
		return nil, false, nil
	}
	opcode := wqe[3]
	if opcode != 0x0a && opcode != 0x0e {
		return nil, false, nil
	}
	inline := int(binary.BigEndian.Uint16(wqe[28:30]))
	if inline > len(wqe)-30 {
		return nil, false, nil
	}
	dataOffset := 32
	if inline > 2 {
		dataOffset += ((inline - 2 + 15) / 16) * 16
	}
	frame := append([]byte(nil), wqe[30:30+inline]...)
	pd := get32(sq.context[48:], "wq", "pd")
	for offset := dataOffset; offset+16 <= len(wqe); offset += 16 {
		ds := wqe[offset : offset+16]
		length := int(binary.BigEndian.Uint32(ds[:4]))
		key := binary.BigEndian.Uint32(ds[4:8])
		address := binary.BigEndian.Uint64(ds[8:])
		if length == 0 {
			continue
		}
		if length > 65536-len(frame) || !m.keyAllows(key, pd, false) {
			return nil, false, nil
		}
		start := len(frame)
		frame = append(frame, make([]byte, length)...)
		if err := m.memory.Read(address, frame[start:]); err != nil {
			return nil, false, dmaFailure("read Ethernet send data", err)
		}
	}
	if len(frame) < 14 {
		return nil, false, nil
	}
	if opcode == 0x0e {
		frames, ok := segmentTCP(frame, int(binary.BigEndian.Uint16(wqe[22:24])))
		return frames, ok, nil
	}
	if len(frame) > 1522 || !checksumPacket(frame, wqe[20]) {
		return nil, false, nil
	}
	return [][]byte{frame}, true, nil
}

func (m *Model) receive(id uint32, rq *nicObject, frame []byte) error {
	wq := rq.context[48:]
	var producer [4]byte
	if err := m.memory.Read(get(wq, "wq", "dbr_addr"), producer[:]); err != nil {
		return dmaFailure("read receive producer", err)
	}
	pending := (binary.BigEndian.Uint32(producer[:]) - (rq.consumer & 0xffff)) & 0xffff
	if pending == 0 || pending > uint32(1)<<rq.ring.logSize {
		return nil
	}
	cqn := get32(rq.context, "rqc", "cqn")
	available, err := m.cqAvailable(cqn)
	if err != nil || !available {
		return err
	}
	wqe := make([]byte, 1<<rq.ring.logStride)
	if err := m.ringTransfer(rq.ring, uint64(rq.consumer)<<rq.ring.logStride, wqe, false); err != nil {
		return err
	}
	pd := get32(wq, "wq", "pd")
	remaining := frame
	var event [64]byte
	event[63] = 0x20
	if get(rq.context, "rqc", "vsd") == 0 && binary.BigEndian.Uint16(frame[12:14]) == 0x8100 && len(frame) >= 18 {
		event[29] |= 1
		copy(event[30:32], frame[14:16])
		frame = append(append([]byte(nil), frame[:12]...), frame[16:]...)
		remaining = frame
	}
	for offset := 0; offset+16 <= len(wqe) && len(remaining) > 0; offset += 16 {
		ds := wqe[offset : offset+16]
		length := int(binary.BigEndian.Uint32(ds[:4]))
		key := binary.BigEndian.Uint32(ds[4:8])
		address := binary.BigEndian.Uint64(ds[8:])
		n := min(length, len(remaining))
		if n == 0 {
			continue
		}
		if !m.keyAllows(key, pd, true) {
			event[63] = 0xe0
			event[55] = 4
			break
		}
		if err := m.memory.Write(address, remaining[:n]); err != nil {
			return dmaFailure("write Ethernet receive data", err)
		}
		remaining = remaining[n:]
	}
	if len(remaining) != 0 {
		event[63] = 0xe0
		event[55] = 1
	}
	binary.BigEndian.PutUint32(event[44:48], uint32(len(frame)&0xffff))
	binary.BigEndian.PutUint32(event[56:60], id)
	binary.BigEndian.PutUint16(event[60:62], uint16(rq.consumer&0xffff))
	rq.consumer++
	return m.completePacket(cqn, event)
}
