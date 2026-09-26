// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package transport

import (
	"encoding/binary"
	"errors"
	"sync/atomic"
	"unsafe"
)

// ringHeaderSize is the shared region's cursor block: an 8-byte write
// cursor and an 8-byte read cursor, both accessed with sync/atomic across
// both processes mapping the same memory.
const ringHeaderSize = 16

// frameHeaderSize is the length prefix of one ring frame.
const frameHeaderSize = 4

// wrapMarker is written in place of a real frame's length prefix when the
// writer must skip to the start of the data region instead of splitting a
// frame across the end of the buffer. It can never collide with a real
// frame: TrySend already rejects payloads over MaxMessage (4096) before
// they reach the ring.
const wrapMarker = 0xffffffff

// sharedRing is a single-producer, single-consumer byte ring living inside
// memory shared between two processes (an mmap'd POSIX shared-memory
// object in real use; TryWrite/TryRead's own tests use an in-process
// slice). Exactly one side of a Link ever writes to a given ring and the
// other only ever reads it - this is not a general-purpose queue. The
// read/write cursors live inside the shared region itself (not as ordinary
// Go struct fields) so atomic operations by either process observe the
// same counters.
type sharedRing struct {
	data  []byte
	write *uint64
	read  *uint64
}

// newSharedRing wraps mem, which must be at least ringHeaderSize+1 bytes and
// 8-byte aligned at offset 0 (true for any mmap'd region: mappings start on
// a page boundary). It does not initialize the cursors: exactly one side -
// whichever creates the segment - must do that once, before either side
// begins using it, with resetSharedRing.
func newSharedRing(mem []byte) (*sharedRing, error) {
	if len(mem) <= ringHeaderSize {
		return nil, errors.New("shared memory region is too small for a ring")
	}
	if uintptr(unsafe.Pointer(&mem[0]))%8 != 0 {
		return nil, errors.New("shared memory region is not 8-byte aligned")
	}
	return &sharedRing{
		data:  mem[ringHeaderSize:],
		write: (*uint64)(unsafe.Pointer(&mem[0])), //nolint:gosec // 8-byte alignment checked above.
		read:  (*uint64)(unsafe.Pointer(&mem[8])), //nolint:gosec // offset 8 keeps the same alignment.
	}, nil
}

// resetSharedRing zero-initializes both cursors. The segment's creator calls
// this once, before publishing its path to the peer that will also map it;
// a side that only opens an existing segment never calls it.
func resetSharedRing(mem []byte) {
	atomic.StoreUint64((*uint64)(unsafe.Pointer(&mem[0])), 0) //nolint:gosec // caller guarantees alignment via newSharedRing's own check.
	atomic.StoreUint64((*uint64)(unsafe.Pointer(&mem[8])), 0) //nolint:gosec // offset 8 keeps the same alignment.
}

func (r *sharedRing) capacity() uint64 { return uint64(len(r.data)) }

// TryWrite writes one length-prefixed frame if there is room right now. It
// never blocks: the caller must retry later on false, matching TrySend's
// existing non-blocking contract.
func (r *sharedRing) TryWrite(payload []byte) bool {
	need := uint64(frameHeaderSize + len(payload))
	cap := r.capacity()
	w := atomic.LoadUint64(r.write)
	rd := atomic.LoadUint64(r.read)
	pos := w % cap
	contiguous := cap - pos
	total := need
	wrap := contiguous < need
	if wrap {
		total = contiguous + need
	}
	if total > cap-(w-rd) {
		return false
	}
	if wrap {
		if contiguous >= frameHeaderSize {
			binary.LittleEndian.PutUint32(r.data[pos:], wrapMarker)
		}
		pos = 0
	}
	binary.LittleEndian.PutUint32(r.data[pos:], uint32(len(payload))) // #nosec G115 -- need <= MaxMessage, checked by the caller before this is reached.
	copy(r.data[pos+frameHeaderSize:], payload)
	atomic.StoreUint64(r.write, w+total)
	return true
}

// TryRead reads one length-prefixed frame if one has been fully published.
// It returns a fresh copy, not a slice aliasing the ring: as soon as the
// read cursor advances, a concurrently-spinning writer may reuse that space,
// and that can happen before this function even returns to its caller, not
// just before the next call. Copying here still avoids the socket syscall
// and its kernel-mediated copy, which is where the actual measured gain
// over the socket path comes from; only the userspace copy remains.
func (r *sharedRing) TryRead() ([]byte, bool) {
	cap := r.capacity()
	rd := atomic.LoadUint64(r.read)
	w := atomic.LoadUint64(r.write)
	if w == rd {
		return nil, false
	}
	pos := rd % cap
	contiguous := cap - pos
	if contiguous < frameHeaderSize {
		rd += contiguous
		pos = 0
		if w == rd {
			atomic.StoreUint64(r.read, rd)
			return nil, false
		}
	} else {
		size := binary.LittleEndian.Uint32(r.data[pos:])
		if size == wrapMarker {
			rd += contiguous
			pos = 0
		}
	}
	// pos is now the start of a real frame header: either it always was, or
	// wrapping moved it there and left at least one more published byte.
	size := binary.LittleEndian.Uint32(r.data[pos:])
	frame := frameHeaderSize + uint64(size)
	payload := make([]byte, size)
	copy(payload, r.data[pos+frameHeaderSize:pos+frame])
	atomic.StoreUint64(r.read, rd+frame)
	return payload, true
}
