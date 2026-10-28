// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import "encoding/binary"

// A nil data slice represents one word in the legacy FIFO. Each DMA segment
// owns its copied payload. There can be at most BootWords legacy markers and
// DMAQueueChunks DMA segments, including a partially consumed segment. Keeping
// separate legacy storage preserves the stock 512-word FIFO count contract.
type bootSegment struct {
	data     []byte
	position int
}

type bootQueue struct {
	segments              [BootWords + DMAQueueChunks]bootSegment
	head, count, dmaCount int
}

func (q *bootQueue) push(data []byte) {
	q.segments[(q.head+q.count)%len(q.segments)] = bootSegment{data: data}
	q.count++
	if data != nil {
		q.dmaCount++
	}
}

func (q *bootQueue) pop() {
	if q.segments[q.head].data != nil {
		q.dmaCount--
	}
	q.segments[q.head] = bootSegment{}
	q.head = (q.head + 1) % len(q.segments)
	q.count--
}

func (q *bootQueue) reset() { *q = bootQueue{} }

func (q *bootQueue) drainWords(legacy *wordFIFO, words []uint64) int {
	n := 0
	for n < len(words) && q.count != 0 {
		s := &q.segments[q.head]
		if s.data == nil {
			words[n] = legacy.pop()
			q.pop()
		} else {
			words[n] = binary.LittleEndian.Uint64(s.data[s.position:])
			s.position += 8
			if s.position == len(s.data) {
				q.pop()
			}
		}
		n++
	}
	return n
}

func (q *bootQueue) drainBytes(legacy *wordFIFO, data []byte) int {
	limit := len(data) &^ 7
	n := 0
	for n < limit && q.count != 0 {
		s := &q.segments[q.head]
		if s.data == nil {
			binary.LittleEndian.PutUint64(data[n:], legacy.pop())
			n += 8
			q.pop()
		} else {
			copied := copy(data[n:limit], s.data[s.position:])
			n += copied
			s.position += copied
			if s.position == len(s.data) {
				q.pop()
			}
		}
	}
	return n
}

// BootDMAAvailable checks the session and queue capacity before a frontend
// copies guest memory. A false result is ordinary backpressure, with no bytes
// consumed. The session is checked again when the copied chunk is committed.
func (b *Board) BootDMAAvailable(session uint64) (bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.checkSession(session, DMADoorbell); err != nil {
		return false, err
	}
	return b.bootOrder.dmaCount < DMAQueueChunks, nil
}

// SendBootDMA transfers ownership of data only on success. The frontend must
// supply a complete private copy, and must never mutate it after acceptance.
// No guest-memory access or disk IO takes place in the model.
func (b *Board) SendBootDMA(session uint64, data []byte) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.checkSession(session, DMADoorbell); err != nil {
		return err
	}
	if len(data) == 0 || len(data)%8 != 0 || len(data) > DMAMaxChunk {
		return b.fail("enqueue boot DMA chunk", DMALength, ErrAccess)
	}
	if b.bootOrder.dmaCount == DMAQueueChunks {
		return b.fail("enqueue boot DMA chunk", DMADoorbell, ErrFull)
	}
	b.bootOrder.push(data)
	b.notifyBoot()
	return nil
}

// ReceiveBootBytes drains whole words into a bounded worker-owned buffer. DMA
// chunks and legacy words retain their submission order, including a final
// stock-daemon padded word submitted after BootControl returns to mode one.
func (b *Board) ReceiveBootBytes(session uint64, data []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.checkSession(session, BootFIFOData); err != nil {
		return 0, err
	}
	return b.bootOrder.drainBytes(&b.boot, data), nil
}
