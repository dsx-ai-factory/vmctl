// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package packet

import (
	"github.com/nvidia-dev/vmctl/devices/mlx5/internal/limits"
	"github.com/nvidia-dev/vmctl/pkg/device"
)

const (
	BARSize         = 32768
	Signature       = 0x00000003504b5435
	Identity        = 0x00
	RXLength        = 0x08
	RXOrigin        = 0x10
	RXAck           = 0x18
	TXLength        = 0x20
	TXDestination   = 0x28
	TXSubmit        = 0x30
	TXResult        = 0x38
	FunctionCounts  = 0x40 // low 16 bits: host; next 16 bits: DPU (including PF)
	EventSequence   = 0x48 // generation of packet, configuration or capacity hints
	EventAck        = 0x50 // acknowledge only the sequence observed before draining
	HostFunctions   = limits.MaxVFs + 1
	DPUFunctions    = 1
	RXData          = 0x100
	TXData          = 0x4000
	frameBufferSize = (MaxFrame + 7) &^ 7 // 64-bit guest MMIO transfers.
)

type BAR struct {
	peers                                   device.Peers
	rx, tx                                  [frameBufferSize]byte
	rxLength, origin, txLength, destination uint64
	result                                  device.SendResult
	sequence, acknowledged                  uint64
}

func NewBAR(peers device.Peers) *BAR { return &BAR{peers: framePeers(peers)} }
func (b *BAR) Reset() {
	b.peers.(*frameTransport).reset()
	b.rxLength = 0
	b.origin = 0
	b.txLength = 0
	b.destination = 0
	b.result = device.SendInvalid
	b.sequence, b.acknowledged = 1, 0
	clear(b.rx[:])
	clear(b.tx[:])
}

// HandleEvents runs on the frontend thread after a peer/authority wakeup.
// Generation acknowledgment cannot clear an arrival concurrent with a guest
// drain. INTx remains asserted until that generation has been handled.
func (b *BAR) HandleEvents() {
	b.poll()
	b.sequence++
}
func (b *BAR) IRQ() bool { return b.sequence != b.acknowledged }
func (b *BAR) poll() {
	if b.rxLength != 0 {
		return
	}
	for range 32 {
		message, ok := b.peers.TryReceive()
		if !ok {
			return
		}
		function, frame, valid := decode(message.Data)
		if !valid {
			continue
		}
		// dpu-b has no packet peer wire (see host.go), so role 3 is never
		// actually observed here yet. This single shared rx path still
		// serializes every origin into one stream with no more than this
		// role tag distinguishing them — effectively one global eswitch view
		// here rather than an independent one per physical port, even though
		// each port's model already carries its own independent eswitch/
		// vport identity.
		role := uint64(0)
		for _, peer := range b.peers.List() {
			if peer.ID == message.From {
				switch peer.Port {
				case "host":
					role = 1
				case "dpu":
					role = 2
				case "dpu-b":
					role = 3
				}
			}
		}
		if role == 0 {
			continue
		}
		b.origin = role<<16 | uint64(function)
		b.rxLength = uint64(len(frame))
		clear(b.rx[:])
		copy(b.rx[:], frame)
		return
	}
	// Rejected messages consumed the callback budget. A valid frame may still
	// be queued behind them, so continue without relying on another arrival.
	notifyPeers(b.peers)
}
func validAccess(offset uint64, size uint32) bool {
	return (size == 1 || size == 2 || size == 4 || size == 8) && offset%uint64(size) == 0 && offset < BARSize && uint64(size) <= BARSize-offset
}
func (b *BAR) Read(offset uint64, size uint32) uint64 {
	if !validAccess(offset, size) {
		return 0
	}
	if size == 8 {
		switch offset {
		case Identity:
			return Signature
		case FunctionCounts:
			return DPUFunctions<<16 | HostFunctions
		case RXLength:
			b.poll()
			return b.rxLength
		case RXOrigin:
			return b.origin
		case TXResult:
			return uint64(b.result)
		case EventSequence:
			return b.sequence
		}
	}
	var value uint64
	if offset >= RXData && offset+uint64(size) <= RXData+frameBufferSize {
		for i := uint64(0); i < uint64(size); i++ {
			value |= uint64(b.rx[offset-RXData+i]) << (i * 8)
		}
	}
	return value
}
func (b *BAR) Write(offset, value uint64, size uint32) {
	if !validAccess(offset, size) {
		return
	}
	if size == 8 {
		switch offset {
		case RXAck:
			if value == 1 {
				b.rxLength = 0
				b.origin = 0
				b.poll()
				if b.rxLength != 0 {
					b.sequence++
				}
			}
			return
		case EventAck:
			if value <= b.sequence && value >= b.acknowledged {
				b.acknowledged = value
			}
			return
		case TXLength:
			b.txLength = value
			return
		case TXDestination:
			b.destination = value
			return
		case TXSubmit:
			if value != 1 {
				return
			}
			b.result = device.SendInvalid
			role := b.destination >> 16
			fn := b.destination & 0xffff
			if role < 1 || role > 3 || fn > 63 || b.txLength < 14 || b.txLength > MaxFrame {
				return
			}
			port := "host"
			switch role {
			case 2:
				port = "dpu"
			case 3:
				port = "dpu-b"
			}
			peer := peerFor(b.peers, port)
			if peer == "" {
				b.result = device.SendUnauthorized
				return
			}
			b.result = b.peers.TrySend(peer, encode(uint16(fn), b.tx[:b.txLength]))
			return
		}
	}
	if offset >= TXData && offset+uint64(size) <= TXData+frameBufferSize {
		for i := uint64(0); i < uint64(size); i++ {
			b.tx[offset-TXData+i] = byte((value >> (i * 8)) & 255)
		}
	}
}
