// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import "encoding/binary"

// AppendLog records an actual endpoint observation using the upstream scratch
// log format (message type 4, module MISC, level INFO). Log messages are bounded
// to the hardware scratch buffer. A reader holds Semaphore0 across its snapshot;
// callers retry ErrFull after that reader releases the semaphore.
func (b *Board) AppendLog(session uint64, message string) error {
	return b.AppendLogLevel(session, 0, message)
}

// AppendLogLevel preserves the firmware format's INFO=0, WARN=1, ERR=2 and
// ASSERT=3 severity. It records observations, never predicted progress.
func (b *Board) AppendLogLevel(session uint64, level uint8, message string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.checkSession(session, ScratchBufferData); err != nil {
		return err
	}
	if level > 3 {
		return b.fail("append log severity", ScratchBufferData, ErrAccess)
	}
	words := (len(message) + 1 + 7) / 8 // Include a NUL terminator.
	if words+1 > len(b.logWords) {
		return b.fail("append log", ScratchBufferData, ErrAccess)
	}
	if b.semaphore != 0 {
		return b.fail("append log while reader owns semaphore", ScratchBufferData, ErrFull)
	}
	if b.logIndex+1+words > len(b.logWords) {
		// Discard only whole older records, preserving a parseable log and
		// the newest observation. This buffer is not an audit log.
		clear(b.logWords[:])
		b.logIndex = 0
	}
	b.logWords[b.logIndex] = uint64(4)<<56 | uint64(words)<<48 | uint64(level)
	b.logIndex++
	for i := range words {
		var data [8]byte
		start := i * 8
		if start < len(message) {
			copy(data[:], message[start:min(start+8, len(message))])
		}
		b.logWords[b.logIndex] = binary.LittleEndian.Uint64(data[:])
		b.logIndex++
	}
	return nil
}
