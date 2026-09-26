// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package transport

import (
	"errors"
	"io"
	"net"
	"os"

	"golang.org/x/sys/unix"
)

// ringSignal is the sentinel frame length used on the socket once both
// peers have negotiated a shared-memory ring: it tells the reader "a frame
// is waiting in the ring," not "read N more bytes from the socket." It can
// never collide with a real inline frame length, which TrySend already caps
// at MaxMessage (4096).
const ringSignal = 0xfffffffe

// openSharedMemory maps an existing, already-sized shared memory object at
// path. vmctl creates and sizes it before offering it in Config; Link never
// creates, truncates, or resizes the file, only maps it.
func openSharedMemory(path string, size int) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if info.Size() < int64(size) {
		return nil, errors.New("shared memory object is smaller than configured")
	}
	return unix.Mmap(int(f.Fd()), 0, size, unix.PROT_READ|unix.PROT_WRITE, unix.MAP_SHARED)
}

// splitSharedRingPair divides one mapped segment into two independent
// halves, each a true single-producer single-consumer ring for one
// direction: a Link is duplex, and sharedRing's own contract requires
// exactly one writer and one reader for its whole lifetime, so the two
// peers of a session can never share a single ring both ways without both
// becoming writers (and readers) of the same cursors. c.Server picks which
// half each side writes, matching the existing convention that the two
// sides of a pair already agree on a Server/client role from their
// BindingID ordering - both processes derive the same split independently,
// with no extra negotiation. Only the half this call returns as write is
// reset: it is the only half this process will ever write to, so resetting
// it here (before any application data or the ready-byte handshake) can
// never race the peer, which only ever reads it, and guarantees a fresh
// session never delivers a frame left over from a prior, torn-down one.
func splitSharedRingPair(mem []byte, server bool) (write, read *sharedRing, err error) {
	if len(mem)%2 != 0 {
		mem = mem[:len(mem)-1]
	}
	half := len(mem) / 2
	firstMem, secondMem := mem[:half], mem[half:]
	first, err := newSharedRing(firstMem)
	if err != nil {
		return nil, nil, err
	}
	second, err := newSharedRing(secondMem)
	if err != nil {
		return nil, nil, err
	}
	if server {
		resetSharedRing(firstMem)
		return first, second, nil
	}
	resetSharedRing(secondMem)
	return second, first, nil
}

// negotiateSharedMemory runs once per session, right after the TLS
// handshake and before any application message is sent or received. It
// maps the configured shared memory (if any), splits it into this
// session's write and read rings, exchanges one byte with the peer over
// the now-authenticated connection confirming both sides are ready to use
// it, and returns rings only if both sides agree. Any failure at any step
// - no configuration, mapping failure, a peer that declines - falls back
// to the existing socket-framed path silently; this never fails the
// connection. The returned cleanup func is always safe to call and always
// unmaps if anything was mapped, whether or not the rings were ultimately
// used.
func negotiateSharedMemory(c Config, conn net.Conn) (write, read *sharedRing, cleanup func()) {
	var mem []byte
	cleanup = func() {
		if mem != nil {
			_ = unix.Munmap(mem)
		}
	}
	if c.SharedMemory != nil {
		var err error
		mem, err = openSharedMemory(c.SharedMemory.Path, c.SharedMemory.Size)
		if err == nil {
			write, read, err = splitSharedRingPair(mem, c.Server)
		}
		if err != nil {
			mem, write, read = nil, nil, nil
		}
	}
	ready := byte(0)
	if write != nil {
		ready = 1
	}
	if _, err := conn.Write([]byte{ready}); err != nil {
		cleanup()
		return nil, nil, func() {}
	}
	var peerReady [1]byte
	if _, err := io.ReadFull(conn, peerReady[:]); err != nil || peerReady[0] == 0 {
		cleanup()
		return nil, nil, func() {}
	}
	return write, read, cleanup
}
