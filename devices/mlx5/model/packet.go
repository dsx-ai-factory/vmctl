// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/binary"

	"github.com/nvidia-dev/vmctl/devices/mlx5/internal/limits"
	"github.com/nvidia-dev/vmctl/devices/mlx5/internal/statistics"
)

// PacketLink connects a function to the DPU server. False applies backpressure;
// implementations copy queued data and never block the frontend callback.
type PacketLink interface {
	TryTransmit([]byte) bool
	TryReceive() ([]byte, bool)
}

// Fields touched on every packet resolve once here instead of on every
// transmit()/receive() call; the fastest packet path is called once per
// frame, and a map lookup by (layout, name) on every field access is
// measurable at that rate.
var (
	wqPd     = field("wq", "pd")
	sqcState = field("sqc", "state")
	sqcCqn   = field32("sqc", "cqn")
	rqcCqn   = field32("rqc", "cqn")
	rqcVsd   = field("rqc", "vsd")
)

func (m *Model) SetPacketLink(link PacketLink) { m.link = link }

func (sq *nicObject) sendRunnable() bool {
	state := getField(sq.context, sqcState)
	// Kernel UMR recovery posts a barrier to the errored QP and waits for
	// WR_FLUSH_ERR before resetting it. No payload DMA is allowed here.
	return state == 1 || sq.registrationOnly && state == 3
}

func (m *Model) transmit(id uint32, sq *nicObject) (bool, error) {
	sq.wait = waitNone
	var producer [4]byte
	if err := m.memory.Read(sq.doorbell+4, producer[:]); err != nil {
		return false, dmaFailure("read send producer", err)
	}
	pc := binary.BigEndian.Uint32(producer[:]) & 0xffff
	pending := (pc - (sq.consumer & 0xffff)) & 0xffff
	if pending == 0 {
		return false, nil
	}
	if pending > uint32(1)<<sq.ring.logSize {
		setField(sq.context, sqcState, 3)
		return false, nil
	}
	cqn := get32Field(sq.context, sqcCqn)
	available, err := m.cqAvailable(cqn)
	if err != nil || !available {
		if err == nil {
			sq.wait = waitCompletion
			m.stats.Add(statistics.TXCompletionWaits, 1)
		}
		return false, err
	}
	var ctrl [16]byte
	if err := m.ringTransfer(sq.ring, uint64(sq.consumer)*64, ctrl[:], false); err != nil {
		return false, err
	}
	opcode := ctrl[3]
	// Internal NOPs bootstrap mlx5e receive polling before it raises the
	// port. Complete them without carrier while retaining packet backpressure.
	// Switchdev representor SQs share the PF's command/DMA context, but
	// connect to independent virtual ports. Check carrier at the FDB
	// destination instead of stopping all of them with the PF uplink.
	if !sq.registrationOnly && opcode != 0 && opcode != 0x2d && m.fdbRoot == 0 && !m.linkUp() {
		sq.wait = waitLink
		m.stats.Add(statistics.TXLinkWaits, 1)
		return false, nil
	}
	ds := int(ctrl[7] & 63)
	blocks := uint32((ds + 3) / 4)
	if sq.registrationOnly && getField(sq.context, sqcState) == 3 {
		return m.failSend(id, sq, ctrl[:], min(max(blocks, 1), pending), 5)
	}
	valid := (!sq.registrationOnly || opcode == 0x25) && ds > 0 && blocks <= pending && binary.BigEndian.Uint32(ctrl[4:8])>>8 == id && uint32(binary.BigEndian.Uint16(ctrl[1:3])) == sq.consumer&0xffff
	if sq.pending == nil && valid && opcode != 0 {
		wqe := make([]byte, ds*16)
		if err := m.ringTransfer(sq.ring, uint64(sq.consumer)*64, wqe, false); err != nil {
			return false, err
		}
		var frames [][]byte
		if opcode == 0x25 {
			valid, err = m.applyUMR(sq, wqe)
		} else if opcode == 0x2d {
			valid = m.writeMeterASO(sq, wqe)
		} else {
			frames, valid, err = m.sendFrames(sq, wqe)
		}
		if err != nil {
			return false, err
		}
		if valid {
			sq.pending = frames
			sq.sent = 0
		}
	}
	if !valid || opcode != 0 && opcode != 0x0a && opcode != 0x0e && opcode != 0x2d && opcode != 0x25 {
		if sq.registrationOnly {
			return m.failSend(id, sq, ctrl[:], min(max(blocks, 1), pending), 2)
		}
		var event [64]byte
		event[63] = 0xd0
		event[55] = 2
		binary.BigEndian.PutUint32(event[56:60], uint32(opcode)<<24|id)
		binary.BigEndian.PutUint16(event[60:62], uint16(sq.consumer&0xffff))
		setField(sq.context, sqcState, 3)
		return false, m.completePacket(cqn, event)
	}
	for sq.sent < len(sq.pending) {
		queued := false
		if m.fdbRoot != 0 {
			queued = m.enqueueSwitch(m.managerVport(), id, sq.pending[sq.sent])
		} else {
			queued = m.link.TryTransmit(sq.pending[sq.sent])
		}
		if !queued {
			sq.wait = waitTransport
			m.stats.Add(statistics.TXTransportWaits, 1)
			return false, nil
		}
		m.counters.tx.record(sq.pending[sq.sent])
		m.stats.Add(statistics.TXPackets, 1)
		m.stats.Add(statistics.TXBytes, uint64(len(sq.pending[sq.sent])))
		sq.sent++
	}
	sq.pending = nil
	sq.sent = 0
	counter := sq.consumer
	sq.consumer += blocks
	// Modes 0 and 1 report errors only; modes 2 and 3 also report success.
	// DPDK uses mode 1 between signaled requests and tracks only their CQEs.
	if ctrl[11]&0x8 != 0 {
		var event [64]byte
		binary.BigEndian.PutUint32(event[56:60], uint32(opcode)<<24|id)
		binary.BigEndian.PutUint16(event[60:62], uint16(counter&0xffff))
		if err := m.completePacket(cqn, event); err != nil {
			return false, err
		}
	}
	return true, nil
}

func (m *Model) failSend(id uint32, sq *nicObject, ctrl []byte, blocks uint32, syndrome byte) (bool, error) {
	var event [64]byte
	event[63] = 0xd0
	event[55] = syndrome
	binary.BigEndian.PutUint32(event[56:60], uint32(ctrl[3])<<24|id)
	binary.BigEndian.PutUint16(event[60:62], uint16(sq.consumer&0xffff))
	if err := m.completePacket(get32Field(sq.context, sqcCqn), event); err != nil {
		return false, err
	}
	sq.consumer += blocks
	sq.pending = nil
	sq.sent = 0
	setField(sq.context, sqcState, 3)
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
	// Validate all fragments before DMA and size the frame once. Growing the
	// slice for each fragment repeatedly copies jumbo/TSO packets and creates
	// avoidable garbage while the frontend holds its callback lock.
	pd := get32Field(sq.context[48:], wqPd)
	total := inline
	for offset := dataOffset; offset+16 <= len(wqe); offset += 16 {
		ds := wqe[offset : offset+16]
		length := int(binary.BigEndian.Uint32(ds[:4]))
		if length == 0 {
			continue
		}
		if length > 65536-total || !m.keyRange(binary.BigEndian.Uint32(ds[4:8]), pd, binary.BigEndian.Uint64(ds[8:]), uint64(length), false) {
			return nil, false, nil
		}
		total += length
	}
	frame := make([]byte, total)
	copy(frame, wqe[30:30+inline])
	start := inline
	for offset := dataOffset; offset+16 <= len(wqe); offset += 16 {
		ds := wqe[offset : offset+16]
		length := int(binary.BigEndian.Uint32(ds[:4]))
		if length == 0 {
			continue
		}
		address := binary.BigEndian.Uint64(ds[8:])
		if ok, err := m.keyTransfer(binary.BigEndian.Uint32(ds[4:8]), pd, address, frame[start:start+length], false); err != nil || !ok {
			return nil, false, err
		}
		start += length
	}
	if len(frame) < 14 {
		return nil, false, nil
	}
	if opcode == 0x0e {
		frames, ok := segmentTCP(frame, int(binary.BigEndian.Uint16(wqe[22:24])))
		return frames, ok, nil
	}
	if len(frame) > limits.MaxFrame || !checksumPacket(frame, wqe[20]) {
		return nil, false, nil
	}
	return [][]byte{frame}, true, nil
}

// receive delivers frame into rq's next posted WQE. The first return value
// reports whether the frame was consumed: false means the RQ has no posted
// WQE or its CQ is momentarily full, and the caller may hold the frame for
// retry instead of treating it as delivered. Every other drop (malformed
// producer, protection fault, undersized buffer) is a guest-driver condition
// that retrying cannot fix, so it counts as consumed.
func (m *Model) receive(rq *nicObject, frame []byte, flowTag uint32) (bool, error) {
	wireFrame := frame
	wq := rq.context[48:]
	var producer [4]byte
	if err := m.memory.Read(rq.doorbell, producer[:]); err != nil {
		return true, dmaFailure("read receive producer", err)
	}
	pending := (binary.BigEndian.Uint32(producer[:]) - (rq.consumer & 0xffff)) & 0xffff
	if pending == 0 {
		m.stats.Add(statistics.RXNoBuffer, 1)
		m.countOutOfBuffer(rq)
		return false, nil
	}
	if pending > uint32(1)<<rq.ring.logSize {
		m.stats.Add(statistics.RXInvalidProducer, 1)
		return true, nil
	}
	cqn := get32Field(rq.context, rqcCqn)
	available, err := m.cqAvailable(cqn)
	if err != nil {
		return true, err
	}
	if !available {
		m.stats.Add(statistics.RXCompletionFull, 1)
		m.countOutOfBuffer(rq)
		return false, nil
	}
	wqe := make([]byte, 1<<rq.ring.logStride)
	if err := m.ringTransfer(rq.ring, uint64(rq.consumer)<<rq.ring.logStride, wqe, false); err != nil {
		return true, err
	}
	pd := get32Field(wq, wqPd)
	remaining := frame
	var event [64]byte
	event[63] = 0x20
	if getField(rq.context, rqcVsd) == 0 && binary.BigEndian.Uint16(frame[12:14]) == 0x8100 && len(frame) >= 18 {
		event[29] |= 1
		copy(event[30:32], frame[14:16])
		frame = append(append([]byte(nil), frame[:12]...), frame[16:]...)
		remaining = frame
	}
	for offset := 0; offset+16 <= len(wqe) && len(remaining) > 0; offset += 16 {
		ds := wqe[offset : offset+16]
		// Bit 31 is MLX5_HW_START_PADDING, not part of the posted capacity.
		length := int(binary.BigEndian.Uint32(ds[:4]) & 0x7fffffff)
		key := binary.BigEndian.Uint32(ds[4:8])
		address := binary.BigEndian.Uint64(ds[8:])
		n := min(length, len(remaining))
		if n == 0 {
			continue
		}
		if !m.keyRange(key, pd, address, uint64(n), true) {
			m.stats.Add(statistics.RXProtectionError, 1)
			event[63] = 0xe0
			event[55] = 4
			break
		}
		if ok, err := m.keyTransfer(key, pd, address, remaining[:n], true); err != nil || !ok {
			return true, err
		}
		remaining = remaining[n:]
	}
	if len(remaining) != 0 {
		if event[55] != 4 {
			m.stats.Add(statistics.RXBufferTooSmall, 1)
		}
		event[63] = 0xe0
		event[55] = 1
	}
	binary.BigEndian.PutUint32(event[44:48], uint32(len(frame)&0xffff))
	binary.BigEndian.PutUint32(event[56:60], flowTag)
	binary.BigEndian.PutUint16(event[60:62], uint16(rq.consumer&0xffff))
	rq.consumer++
	if err := m.completePacket(cqn, event); err != nil {
		return true, err
	}
	if event[63] == 0x20 {
		m.counters.rx.record(wireFrame)
		m.stats.Add(statistics.RXPackets, 1)
		m.stats.Add(statistics.RXBytes, uint64(len(frame)))
	}
	return true, nil
}
