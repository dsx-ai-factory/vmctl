// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package device defines the in-process native PCI device contract.
package device

// PeerID identifies an authorized remote attachment, independently of its port.
type PeerID string

// PeerInfo describes one member. Port is a role and need not be unique.
type PeerInfo struct {
	ID        PeerID
	Port      string
	Connected bool
}

type Message struct {
	From PeerID
	Data []byte
}

type SendResult uint8

const MaxMessageSize = 4096

const (
	SendInvalid      SendResult = iota // Empty or oversized payload.
	SendQueued                         // Accepted locally; delivery is not acknowledged.
	SendFull                           // This peer's outgoing queue is full.
	SendDisconnected                   // This authorized peer is currently offline.
	SendUnauthorized                   // The destination is outside authorized membership.
)

// Peers is the membership and messaging capability supplied by vmctl core.
// List returns a detached snapshot, including authorized disconnected peers.
// Membership is fixed for the attachment's lifetime; port names need not be
// unique. Calls never wait for network I/O. Queues are bounded per peer.
// Empty payloads and payloads larger than MaxMessageSize return SendInvalid.
// TrySend copies the payload. SendQueued means queued locally, not delivered.
// Messages are ordered per peer connection; there is no order across peers.
// A disconnect discards queued messages; delivery acknowledgements belong to
// the device protocol. TryReceive transfers ownership of Data to the caller
// and fairly polls peers so a busy sender cannot starve the others.
type Peers interface {
	List() []PeerInfo
	TrySend(to PeerID, data []byte) SendResult
	TryReceive() (Message, bool)
}

// Model runs on QEMU's main thread. Read and Write describe little-endian BAR0
// accesses. IRQ is a level, sampled on that same thread. No method may block on
// its peers. Transport, authentication and reconnection belong to the framework.
type Model interface {
	Read(offset uint64, size uint32) uint64
	Write(offset, value uint64, size uint32)
	Reset()
	IRQ() bool
}

type Factory func(port string, peers Peers) (Model, error)
