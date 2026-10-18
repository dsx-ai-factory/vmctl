// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package management

import (
	"encoding/binary"
	"time"

	"github.com/nvidia-dev/vmctl/pkg/device"
)

// icmdIdleTimeout bounds an abandoned MFT transaction, not its total duration.
// Active mailbox traffic renews ownership. This exceeds the two-second command
// response deadline and permits recovery after a caller is killed by its probe.
const icmdIdleTimeout = 10 * time.Second

// Gateway implements the functional VSC, CR-space identity, ICMD semaphore and
// register-access command mailbox consumed by unmodified MFT. Persistent
// registers are executed by the server, never cached as client firmware state.
type Gateway struct {
	peers                                   device.Peers
	space, ticket, semaphore, address, data uint32
	icmdSemaphore, command                  uint32
	mailbox                                 [MailboxSize]byte
	sequence, pending                       uint64
	destination                             device.PeerID
	deadline                                time.Time
	icmdActivity                            time.Time
	// Trace observes a complete submitted register request, when enabled.
	Trace func([]byte)
	// Preboot exposes the NIC's Ethernet boot registers in VSC address space 4.
	// These callbacks share the frontend's serialized device context.
	PrebootRead  func(uint32) uint32
	PrebootWrite func(uint32, uint32)
}

func NewGateway(peers device.Peers) *Gateway {
	return &Gateway{peers: peers, sequence: uint64(time.Now().UnixNano())}
}
func (g *Gateway) Reset() {
	g.space, g.ticket, g.semaphore, g.address, g.data = 0, 0, 0, 0, 0
	g.icmdSemaphore, g.command, g.pending, g.destination = 0, 0, 0, ""
	clear(g.mailbox[:])
	g.icmdActivity = time.Time{}
}
func (g *Gateway) Read(offset uint64, size uint32) uint64 {
	if (size != 1 && size != 2 && size != 4) || offset%uint64(size) != 0 || offset+uint64(size) > 24 {
		return 0
	}
	var v uint32
	switch offset &^ 3 {
	case 0: // functional VSC type 0; bytes 0–2 are supplied by PCI frontend.
	case 4:
		v = g.space
		switch g.space {
		case 1, 2, 3, 10:
			v |= 1 << 29
		case 4:
			if g.PrebootRead != nil && g.PrebootWrite != nil {
				v |= 1 << 29
			}
		}
	case 8:
		g.ticket++
		if g.ticket == 0 {
			g.ticket++
		}
		v = g.ticket
	case 12:
		v = g.semaphore
	case 16:
		v = g.address
	case 20:
		v = g.data
	}
	return uint64(v>>(8*(offset%4))) & (uint64(1)<<(size*8) - 1)
}
func (g *Gateway) Write(offset, value uint64, size uint32) {
	// The space selector is a 16-bit field; firmware drivers need not write
	// the adjacent, read-only status bytes.
	if offset == 4 && size == 2 {
		g.space = uint32(value & 0xffff)
		return
	}
	if size != 4 || offset%4 != 0 {
		return
	}
	v := uint32(value & 0xffffffff)
	switch offset {
	case 4:
		g.space = v & 0xffff
	case 12:
		if v == 0 || g.semaphore == 0 {
			g.semaphore = v
		}
	case 20:
		g.data = v
	case 16:
		g.address = v
		if g.semaphore == 0 || v&0x3 != 0 {
			g.address ^= 1 << 31
			g.address |= 1 << 30
			return
		}
		address := v & 0x3fffffff
		if v&(1<<31) != 0 {
			g.writeSpace(address, g.data)
		} else {
			g.data = g.readSpace(address)
		}
		g.address ^= 1 << 31
	}
}

func (g *Gateway) readSpace(address uint32) uint32 {
	g.expireICMD()
	switch g.space {
	case 4:
		if g.PrebootRead != nil {
			return g.PrebootRead(address)
		}
	case 2:
		switch address {
		case 0xf0014:
			return 0x214
		case 0xb5f04:
			return 0
		}
	case 10:
		if address == 0 {
			return g.icmdSemaphore
		}
	case 1, 3:
		g.touchICMD(address)
		switch address {
		case 0:
			g.poll()
			return g.command
		case 0x1000:
			return MailboxSize
		case 0x1008:
			return 0
		}
		if address >= 0x100000 && address <= 0x100000+MailboxSize-4 {
			return binary.BigEndian.Uint32(g.mailbox[address-0x100000:])
		}
	}
	return 0
}
func (g *Gateway) writeSpace(address, value uint32) {
	g.expireICMD()
	switch g.space {
	case 4:
		if g.PrebootWrite != nil {
			g.PrebootWrite(address, value)
		}
	case 10:
		if address == 0 && (value == 0 || g.icmdSemaphore == 0) {
			g.icmdSemaphore = value
			g.icmdActivity = time.Now()
			if value == 0 && g.pending != 0 {
				g.pending, g.command = 0, 0
				clear(g.mailbox[:])
			}
		}
	case 1, 3:
		if g.icmdSemaphore == 0 || g.command&1 != 0 {
			return
		}
		g.touchICMD(address)
		if address == 0 {
			g.command = value & 0xffff0001
			if value&1 != 0 {
				g.submit()
			}
		} else if address >= 0x100000 && address <= 0x100000+MailboxSize-4 {
			binary.BigEndian.PutUint32(g.mailbox[address-0x100000:], value)
		}
	}
}

// Semaphore polling is not owner activity: otherwise a waiting contender
// would keep an abandoned lock alive forever. Only command/mailbox accesses
// under an acquired ICMD semaphore renew the idle deadline.
func (g *Gateway) touchICMD(address uint32) {
	if g.icmdSemaphore != 0 && (address == 0 || address >= 0x100000 && address <= 0x100000+MailboxSize-4) {
		g.icmdActivity = time.Now()
	}
}

func (g *Gateway) expireICMD() {
	if g.icmdSemaphore == 0 || time.Since(g.icmdActivity) < icmdIdleTimeout {
		return
	}
	// Invalidate the old correlation ID before admitting another owner. Late
	// replies are discarded by poll; never replay a possibly applied NV write.
	g.icmdSemaphore, g.pending, g.command, g.destination = 0, 0, 0, ""
	g.icmdActivity = time.Time{}
	clear(g.mailbox[:])
}

func (g *Gateway) submit() {
	if g.command>>16 != 0x9001 {
		g.complete(7)
		return
	}
	if _, _, _, valid := RegisterRequest(g.mailbox[:]); !valid {
		g.complete(3)
		return
	}
	if g.Trace != nil {
		g.Trace(g.mailbox[:])
	}
	g.sequence++
	if g.sequence == 0 {
		g.sequence++
	}
	f := NewFrame(g.sequence, g.mailbox[:])
	g.destination = serverPeer(g.peers)
	if g.destination == "" || g.peers.TrySend(g.destination, f[:]) != device.SendQueued {
		g.complete(6)
		return
	}
	g.pending, g.deadline = f.ID(), time.Now().Add(2*time.Second)
}
func (g *Gateway) complete(status uint32) {
	g.pending = 0
	g.command = g.command&0xffff0000 | status<<8
}
func (g *Gateway) poll() {
	if g.pending == 0 {
		return
	}
	for range 64 {
		message, ok := g.peers.TryReceive()
		if !ok {
			break
		}
		f, valid := Decode(message.Data)
		if !valid || !f.Reply() || message.From != g.destination || f.ID() != g.pending {
			continue
		}
		copy(g.mailbox[:], f[24:])
		g.complete(0)
		return
	}
	if time.Now().After(g.deadline) {
		g.complete(6)
	}
}

// RegisterRequest validates the operation and register TLVs in the ICMD
// mailbox. Register payloads remain in their native big-endian wire format.
func RegisterRequest(b []byte) (uint16, byte, []byte, bool) {
	if len(b) < 20 || binary.BigEndian.Uint16(b[:2]) != 0x0804 || b[2] != 0 || b[3] != 0 || b[6] != 1 && b[6] != 2 || b[7] != 1 {
		return 0, 0, nil, false
	}
	tlv := binary.BigEndian.Uint16(b[16:18])
	n := int(tlv&0x7ff)*4 - 4
	if tlv>>11 != 3 || n <= 0 || n > 512 || 20+n > len(b) || binary.BigEndian.Uint16(b[18:20]) != 0 {
		return 0, 0, nil, false
	}
	return binary.BigEndian.Uint16(b[4:6]), b[6], b[20 : 20+n], true
}
