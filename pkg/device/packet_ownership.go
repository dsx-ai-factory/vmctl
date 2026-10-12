// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package device

// Packet buffers have one owner. Consume methods take ownership on every result,
// including rejection. The caller must not retain aliases after calling them.
// Borrowed APIs (TrySend/TransmitResult) retain their existing copy contracts.
// Bounded size-class caches avoid boxing []byte in sync.Pool on every release.
var packetBuffers = [...]chan []byte{make(chan []byte, 256), make(chan []byte, 256), make(chan []byte, 1024)}
var packetSizes = [...]int{2048, 16384, 65536}

// AcquirePacket returns exclusive, uninitialized storage. Initialize every byte
// before exposing it. The caller must eventually transfer or ReleasePacketConsume.
func AcquirePacket(size int) []byte {
	for i, capacity := range packetSizes {
		if size > capacity {
			continue
		}
		select {
		case b := <-packetBuffers[i]:
			if cap(b) >= size {
				return b[:size]
			}
		default:
		}
		return make([]byte, size, capacity)
	}
	return make([]byte, size)
}

// ReleasePacketConsume consumes exclusive storage. No alias may be read, written,
// or released afterward. Oversized buffers and excess cached buffers are collected.
func ReleasePacketConsume(b []byte) {
	if cap(b) == 0 {
		return
	}
	for i, capacity := range packetSizes {
		if cap(b) > capacity {
			continue
		}
		select {
		case packetBuffers[i] <- b[:0]:
		default:
		}
		return
	}
}

type PacketConsumer interface{ TransmitConsume([]byte) SendResult }
type PeerConsumer interface {
	SendConsume(PeerID, []byte) SendResult
}

// SendConsume consumes data even when the peer implementation only supports the
// borrowed copying API. Borrowing ends before the buffer is returned to the pool.
func SendConsume(peers Peers, to PeerID, data []byte) SendResult {
	if p, ok := peers.(PeerConsumer); ok {
		return p.SendConsume(to, data)
	}
	result := peers.TrySend(to, data)
	ReleasePacketConsume(data)
	return result
}
