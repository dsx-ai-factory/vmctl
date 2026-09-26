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

// negotiateSharedMemory runs once per session, right after the TLS
// handshake and before any application message is sent or received. It
// maps the configured shared memory (if any), exchanges one byte with the
// peer over the now-authenticated connection confirming both sides are
// ready to use it, and returns a ring only if both sides agree. Any
// failure at any step - no configuration, mapping failure, a peer that
// declines - falls back to the existing socket-framed path silently; this
// never fails the connection. The returned cleanup func is always safe to
// call and always unmaps if anything was mapped, whether or not the ring
// was ultimately used.
func negotiateSharedMemory(c Config, conn net.Conn) (ring *sharedRing, cleanup func()) {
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
			ring, err = newSharedRing(mem)
		}
		if err != nil {
			mem, ring = nil, nil
		}
	}
	ready := byte(0)
	if ring != nil {
		ready = 1
	}
	if _, err := conn.Write([]byte{ready}); err != nil {
		cleanup()
		return nil, func() {}
	}
	var peerReady [1]byte
	if _, err := io.ReadFull(conn, peerReady[:]); err != nil || peerReady[0] == 0 {
		cleanup()
		return nil, func() {}
	}
	return ring, cleanup
}
