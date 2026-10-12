// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package packet

import (
	"github.com/nvidia-dev/vmctl/devices/mlx5/internal/limits"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/pkg/device"
	"log"
)

const (
	BARSize            = 32768
	Signature          = 0x00000003504b5435
	Identity           = 0x00
	RXLength           = 0x08
	RXOrigin           = 0x10
	RXAck              = 0x18
	TXLength           = 0x20
	TXDestination      = 0x28
	TXSubmit           = 0x30
	TXResult           = 0x38
	FunctionCounts     = 0x40 // low 16 bits: host; next 16 bits: DPU (including PF)
	EventSequence      = 0x48 // generation of packet, configuration or capacity hints
	EventAck           = 0x50 // acknowledge only the sequence observed before draining
	SecondaryFunctions = 0x58 // dpu-b function count; zero on older devices
	Features           = 0x60
	TXAddress          = 0x68
	RXAddress          = 0x70
	RXFetch            = 0x78
	RXResult           = 0x80
	BatchRXAddress     = 0x88
	BatchRXFetch       = 0x90
	BatchRXResult      = 0x98
	BatchRXAck         = 0xa0
	BatchRXReady       = 0xa8
	BatchTXAddress     = 0xb0
	BatchTXSubmit      = 0xb8
	BatchTXResult      = 0xc0 // consumed count in low word, SendResult in high word
	BatchTXReady       = 0xc8
	FeatureDMA         = 1
	FeatureBatchRX     = 2
	FeatureBatchTX     = 4
	HostFunctions      = limits.MaxVFs + 1
	DPUFunctions       = 1
	RXData             = 0x100
	TXData             = 0x4000
	frameBufferSize    = (MaxFrame + 7) &^ 7 // 64-bit guest MMIO transfers.
)

type BAR struct {
	// Reused only on the serialized frontend thread.
	txWire                        []byte
	memory                        device.Memory
	txAddress, rxAddress          uint64
	rxResult                      device.SendResult
	batchAddress, batchResult     uint64
	batch                         []byte
	batchValid                    bool
	batchTXAddress, batchTXResult uint64
	batchTX                       []byte
	peers                         device.Peers
	// Separate byte allocations can cross the native DMA cgo boundary without
	// exposing this struct's Go pointers to C.
	rx, tx                                  []byte
	rxLength, origin, txLength, destination uint64
	result                                  device.SendResult
	sequence, acknowledged                  uint64
}

func NewBAR(peers device.Peers) *BAR {
	return &BAR{peers: peers, rx: make([]byte, frameBufferSize), tx: make([]byte, frameBufferSize)}
}

// NewDMABAR adds synchronous whole-frame transfers. Peer wakeups never access
// these addresses: the guest owns buffer lifetime and initiates every DMA.
func NewDMABAR(peers device.Peers, memory device.Memory) *BAR {
	b := NewBAR(peers)
	b.memory = memory
	return b
}
func (b *BAR) Reset() {
	b.rxLength = 0
	b.origin = 0
	b.txLength = 0
	b.destination = 0
	b.result = device.SendInvalid
	b.rxResult = device.SendInvalid
	b.txAddress, b.rxAddress = 0, 0
	b.batchAddress, b.batchResult, b.batchValid = 0, 0, false
	b.batchTXAddress, b.batchTXResult = 0, 0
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
		// Derive origin from authenticated peer membership, not frame bytes.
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
		case Features:
			if b.memory != nil {
				return FeatureDMA | FeatureBatchRX | FeatureBatchTX
			}
			return 0
		case RXResult:
			return uint64(b.rxResult)
		case BatchRXResult:
			return b.batchResult
		case BatchRXReady:
			if b.batchAddress != 0 {
				return 1
			}
			return 0
		case BatchTXResult:
			return b.batchTXResult
		case BatchTXReady:
			if b.batchTXAddress != 0 {
				return 1
			}
			return 0
		case SecondaryFunctions:
			return DPUFunctions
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
	if err := b.WriteChecked(offset, value, size); err != nil {
		// A guest buffer fault is recoverable; status reports failure and the
		// unacknowledged RX frame remains available for retry.
		log.Printf("warning: %v", err)
	}
}

func (b *BAR) WriteChecked(offset, value uint64, size uint32) error {
	if !validAccess(offset, size) {
		return nil
	}
	if size == 8 {
		switch offset {
		case BatchTXAddress:
			if b.memory != nil {
				b.batchTXAddress = value
			}
			return nil
		case BatchTXSubmit:
			return b.submitBatch(value)
		case BatchRXAddress:
			if b.memory != nil {
				b.batchAddress = value
			}
			return nil
		case BatchRXFetch:
			return b.fetchBatch(value)
		case BatchRXAck:
			if value == 1 {
				b.batchValid = false
				b.batchResult = 0
				b.poll()
				if b.rxLength != 0 {
					b.sequence++
				}
			}
			return nil
		case TXAddress:
			if b.memory != nil {
				b.txAddress = value
			}
			return nil
		case RXAddress:
			if b.memory != nil {
				b.rxAddress = value
			}
			return nil
		case RXFetch:
			b.rxResult = device.SendInvalid
			if value != 1 || b.memory == nil || b.rxAddress == 0 || b.rxLength == 0 || b.rxAddress > ^uint64(0)-b.rxLength {
				return nil
			}
			if err := b.memory.Write(b.rxAddress, b.rx[:b.rxLength]); err != nil {
				return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "mlx5 packet RX DMA failed", Cause: err}
			}
			b.rxResult = device.SendQueued
			return nil
		case RXAck:
			if value == 1 {
				b.rxLength = 0
				b.origin = 0
				b.poll()
				if b.rxLength != 0 {
					b.sequence++
				}
			}
			return nil
		case EventAck:
			if value <= b.sequence && value >= b.acknowledged {
				b.acknowledged = value
			}
			return nil
		case TXLength:
			b.txLength = value
			return nil
		case TXDestination:
			b.destination = value
			return nil
		case TXSubmit:
			if value != 1 {
				return nil
			}
			b.result = device.SendInvalid
			role := b.destination >> 16
			fn := b.destination & 0xffff
			if role < 1 || role > 3 || fn > 63 || b.txLength < 14 || b.txLength > MaxFrame {
				return nil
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
				return nil
			}
			if b.txAddress != 0 {
				if b.memory == nil || b.txAddress > ^uint64(0)-b.txLength {
					return nil
				}
				if err := b.memory.Read(b.txAddress, b.tx[:b.txLength]); err != nil {
					return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "mlx5 packet TX DMA failed", Cause: err}
				}
			}
			b.txWire = encodeInto(b.txWire, uint16(fn), b.tx[:b.txLength])
			b.result = b.peers.TrySend(peer, b.txWire)
			return nil
		}
	}
	if offset >= TXData && offset+uint64(size) <= TXData+frameBufferSize {
		for i := uint64(0); i < uint64(size); i++ {
			b.tx[offset-TXData+i] = byte((value >> (i * 8)) & 255)
		}
	}
	return nil
}
