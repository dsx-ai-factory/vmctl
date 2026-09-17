// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package model implements the initial RShim PCI register/FIFO experiment.
// It deliberately does not claim compatibility with upstream rshim yet.
package model

import (
	"encoding/binary"
	"fmt"

	"github.com/nvidia-dev/vmctl/pkg/device"
)

const (
	// Prototype registers live outside the future BlueField register window.
	// Keep these explicit so experiments never masquerade as real hardware ABI.
	Revision        = 0xf0000
	Status          = 0xf0008
	TX              = 0xf0010
	RX              = 0xf0018
	InterruptEnable = 0xf0020
	Control         = 0xf0028
	Scratch         = 0xf0030
	StatusConnected = 1
	StatusRX        = 2
	StatusOverflow  = 4
	StatusInvalid   = 8
)

type Model struct {
	peer      device.Peer
	interrupt bool
	errors    uint64
	scratch   uint64
}

func New(port string, peer device.Peer) (device.Model, error) {
	if port != "host" && port != "bmc" {
		return nil, fmt.Errorf("unknown RShim port %q", port)
	}
	return &Model{peer: peer}, nil
}

func (m *Model) Read(offset uint64, size uint32) uint64 {
	if size != 8 || offset%8 != 0 {
		m.errors |= StatusInvalid
		return 0
	}
	switch offset {
	case Revision:
		return 1
	case Status:
		value := m.errors
		if m.peer.Connected() {
			value |= StatusConnected
		}
		if m.peer.Pending() != 0 {
			value |= StatusRX
		}
		return value | uint64(m.peer.Pending())<<32 // #nosec G115 -- Peer.Pending is a non-negative queue length, bounded to 256 messages by the framework.
	case RX:
		data, ok := m.peer.TryReceive()
		if !ok {
			return 0
		}
		if len(data) != 8 {
			m.errors |= StatusInvalid
			return 0
		}
		return binary.LittleEndian.Uint64(data)
	case InterruptEnable:
		if m.interrupt {
			return 1
		}
		return 0
	case Scratch:
		return m.scratch
	default:
		m.errors |= StatusInvalid
		return 0
	}
}

func (m *Model) Write(offset, value uint64, size uint32) {
	if size != 8 || offset%8 != 0 {
		m.errors |= StatusInvalid
		return
	}
	switch offset {
	case TX:
		var data [8]byte
		binary.LittleEndian.PutUint64(data[:], value)
		if !m.peer.TrySend(data[:]) {
			m.errors |= StatusOverflow
		}
	case Status:
		m.errors &^= value
	case InterruptEnable:
		m.interrupt = value&1 != 0
	case Control:
		if value&1 != 0 {
			m.Reset()
		}
	case Scratch:
		m.scratch = value
	default:
		m.errors |= StatusInvalid
	}
}

func (m *Model) Reset() {
	m.interrupt, m.errors, m.scratch = false, 0, 0
	// Bound reset work even if the remote endpoint continues transmitting.
	for count := m.peer.Pending(); count > 0; count-- {
		m.peer.TryReceive()
	}
}

func (m *Model) IRQ() bool { return m.interrupt && m.peer.Pending() != 0 }
