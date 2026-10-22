// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

// wordFIFO never allocates after construction and never overwrites unread data.
// Its owner serializes access. Capacity and status use 64-bit words, not bytes.
type wordFIFO struct {
	words       []uint64
	head, count int
}

func newFIFO(capacity int) wordFIFO { return wordFIFO{words: make([]uint64, capacity)} }
func (q *wordFIFO) reset()          { clear(q.words); q.head, q.count = 0, 0 }
func (q *wordFIFO) push(word uint64) {
	q.words[(q.head+q.count)%len(q.words)] = word
	q.count++
}
func (q *wordFIFO) pop() uint64 {
	word := q.words[q.head]
	q.words[q.head] = 0
	q.head = (q.head + 1) % len(q.words)
	q.count--
	return word
}
func (q *wordFIFO) drain(words []uint64) int {
	n := min(len(words), q.count)
	for i := range n {
		words[i] = q.pop()
	}
	return n
}
