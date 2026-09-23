// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package packet

import (
	"bytes"
	"encoding/binary"

	"github.com/nvidia-dev/vmctl/pkg/device"
)

const fragmentMagic = "MLX5FRG1"
const fragmentHeader = 16

type assembly struct {
	sequence uint32
	total    int
	data     []byte
}

// frameTransport preserves the core's 4 KiB message limit. One bounded frame
// per peer can be assembled; ordered fragments retain authenticated origin.
// SendFull retains progress so a caller retry cannot duplicate earlier chunks.
type frameTransport struct {
	device.Peers
	sequence uint32
	pending  []byte
	target   device.PeerID
	offset   uint16
	total    uint16
	incoming map[device.PeerID]assembly
}

func (p *frameTransport) Notify() { notifyPeers(p.Peers) }

func framePeers(peers device.Peers) device.Peers {
	if _, ok := peers.(*frameTransport); ok {
		return peers
	}
	return &frameTransport{Peers: peers, incoming: make(map[device.PeerID]assembly)}
}

func (p *frameTransport) reset() {
	p.pending = nil
	p.incoming = make(map[device.PeerID]assembly)
}

func (p *frameTransport) discardPeer(target device.PeerID, function uint16) {
	belongs := func(wire []byte) bool {
		return len(wire) >= 10 && bytes.Equal(wire[:8], magic) && binary.LittleEndian.Uint16(wire[8:]) == function
	}
	if (target == "" || p.target == target) && belongs(p.pending) {
		p.pending = nil
	}
	for peer, part := range p.incoming {
		if (target == "" || peer == target) && belongs(part.data) {
			delete(p.incoming, peer)
		}
	}
}

func (p *frameTransport) TrySend(to device.PeerID, wire []byte) device.SendResult {
	total := len(wire)
	if total == 0 || total > 16+MaxFrame {
		return device.SendInvalid
	}
	if p.pending != nil && p.target != to {
		return device.SendFull // Another role cannot interrupt a partial frame.
	}
	if p.pending == nil {
		if len(wire) <= device.MaxMessageSize {
			return p.Peers.TrySend(to, wire)
		}
		p.pending, p.target, p.offset, p.total = bytes.Clone(wire), to, 0, uint16(total)
		p.sequence++
	} else if !bytes.Equal(p.pending, wire) {
		return device.SendInvalid
	}
	for p.offset < p.total {
		end := p.offset + min(p.total-p.offset, uint16(device.MaxMessageSize-fragmentHeader))
		fragment := make([]byte, fragmentHeader+int(end-p.offset))
		copy(fragment, fragmentMagic)
		binary.LittleEndian.PutUint16(fragment[8:], p.total)
		binary.LittleEndian.PutUint16(fragment[10:], p.offset)
		binary.LittleEndian.PutUint32(fragment[12:], p.sequence)
		copy(fragment[fragmentHeader:], p.pending[p.offset:end])
		result := p.Peers.TrySend(to, fragment)
		if result != device.SendQueued {
			if result != device.SendFull {
				p.pending = nil
			}
			return result
		}
		p.offset = end
	}
	p.pending = nil
	return device.SendQueued
}

func (p *frameTransport) TryReceive() (device.Message, bool) {
	allowed := make(map[device.PeerID]bool)
	for _, peer := range p.Peers.List() {
		allowed[peer.ID] = true
	}
	for peer := range p.incoming {
		if !allowed[peer] {
			delete(p.incoming, peer)
		}
	}
	for range 64 {
		message, ok := p.Peers.TryReceive()
		if !ok {
			return device.Message{}, false
		}
		if !allowed[message.From] {
			continue
		}
		wire := message.Data
		if len(wire) < 8 || string(wire[:8]) != fragmentMagic {
			return message, true
		}
		if len(wire) <= fragmentHeader || len(wire) > device.MaxMessageSize {
			delete(p.incoming, message.From)
			continue
		}
		total := int(binary.LittleEndian.Uint16(wire[8:]))
		offset := int(binary.LittleEndian.Uint16(wire[10:]))
		sequence := binary.LittleEndian.Uint32(wire[12:])
		payload := wire[fragmentHeader:]
		if total <= device.MaxMessageSize || total > 16+MaxFrame || offset > total || len(payload) > total-offset {
			delete(p.incoming, message.From)
			continue
		}
		part := p.incoming[message.From]
		if offset == 0 {
			part = assembly{sequence: sequence, total: total, data: make([]byte, 0, total)}
		}
		if part.sequence != sequence || part.total != total || len(part.data) != offset {
			delete(p.incoming, message.From)
			continue
		}
		part.data = append(part.data, payload...)
		if len(part.data) == total {
			delete(p.incoming, message.From)
			return device.Message{From: message.From, Data: part.data}, true
		}
		p.incoming[message.From] = part
	}
	p.Notify()
	return device.Message{}, false
}
