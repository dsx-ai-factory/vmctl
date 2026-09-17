// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package device defines the in-process native PCI device contract.
package device

// Peer is an already-authorized, ordered message channel. Calls never wait for
// network I/O. Messages accepted before a disconnect may be lost; a device must
// use its own acknowledgements if it needs delivery guarantees. Messages are
// copied by the implementation and bounded to 4096 bytes.
type Peer interface {
	Connected() bool
	TrySend([]byte) bool
	TryReceive() ([]byte, bool)
	Pending() int
}

// Model runs on QEMU's main thread. Read and Write describe little-endian BAR0
// accesses. IRQ is a level, sampled on that same thread. No method may block on
// its peer. Transport, authentication and reconnection belong to the framework.
type Model interface {
	Read(offset uint64, size uint32) uint64
	Write(offset, value uint64, size uint32)
	Reset()
	IRQ() bool
}

type Factory func(port string, peer Peer) (Model, error)
