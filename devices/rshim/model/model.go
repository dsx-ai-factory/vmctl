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
	FIFOSize        = 256
)

type Model struct {
	peers     device.Peers
	peer      device.PeerID
	rx        []uint64
	interrupt bool
	errors    uint64
	scratch   uint64
}

func New(port string, peers device.Peers) (device.Model, error) {
	if port != "host" && port != "bmc" {
		return nil, fmt.Errorf("unknown RShim port %q", port)
	}
	if peers == nil {
		return nil, fmt.Errorf("RShim requires one complementary peer")
	}
	members := peers.List()
	opposite := "host"
	if port == "host" {
		opposite = "bmc"
	}
	if len(members) != 1 || members[0].ID == "" || members[0].Port != opposite {
		return nil, fmt.Errorf("RShim requires one %s peer", opposite)
	}
	return &Model{peers: peers, peer: members[0].ID}, nil
}

func (m *Model) receive() {
	// Device-owned FIFO state is separate from core's per-peer transport queues.
	// Bound work even if a peer continuously sends invalid messages.
	for budget := FIFOSize; budget > 0 && len(m.rx) < FIFOSize; budget-- {
		message, ok := m.peers.TryReceive()
		if !ok {
			return
		}
		if message.From != m.peer || len(message.Data) != 8 {
			m.errors |= StatusInvalid
			continue
		}
		m.rx = append(m.rx, binary.LittleEndian.Uint64(message.Data))
	}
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
		m.receive()
		value := m.errors
		for _, peer := range m.peers.List() {
			if peer.ID == m.peer && peer.Connected {
				value |= StatusConnected
			}
		}
		if len(m.rx) != 0 {
			value |= StatusRX
		}
		return value | uint64(len(m.rx))<<32 // #nosec G115 -- the device FIFO length is non-negative and bounded to FIFOSize.
	case RX:
		m.receive()
		if len(m.rx) == 0 {
			return 0
		}
		word := m.rx[0]
		m.rx = m.rx[1:]
		return word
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
		switch m.peers.TrySend(m.peer, data[:]) {
		case device.SendQueued:
		case device.SendDisconnected, device.SendFull:
			m.errors |= StatusOverflow
		default:
			m.errors |= StatusInvalid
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
	m.rx = nil
	// Bound reset work even if the remote endpoint continues transmitting.
	for range FIFOSize {
		if _, ok := m.peers.TryReceive(); !ok {
			break
		}
	}
}

func (m *Model) IRQ() bool {
	m.receive()
	return m.interrupt && len(m.rx) != 0
}
