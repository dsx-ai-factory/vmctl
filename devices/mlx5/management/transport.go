// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package management implements the client PCI management gateway and DPU
// server register transport. All frontend callbacks are bounded and nonblocking.
package management

import (
	"bytes"
	"encoding/binary"

	"github.com/nvidia-dev/vmctl/devices/mlx5/control"
	"github.com/nvidia-dev/vmctl/pkg/device"
)

const (
	MailboxSize = 1024
	WireSize    = 24 + MailboxSize
	BARSize     = 4096
	Signature   = 0x3147455235584c4d
	Identity    = 0
	State       = 8
	Doorbell    = 16
	Caller      = 24
	Result      = 32
	Input       = 0x100
	Output      = 0x800
)

var magic = []byte("MLX5REG1")

func IsMessage(b []byte) bool { return len(b) >= 8 && bytes.Equal(b[:8], magic) }

// Frame carries a complete ICMD register-access mailbox, without a caller role.
// Role comes from authenticated peer membership at the server attachment.
type Frame [WireSize]byte

func NewFrame(id uint64, payload []byte) Frame {
	var f Frame
	copy(f[:8], magic)
	binary.LittleEndian.PutUint64(f[8:16], id)
	copy(f[24:], payload)
	return f
}
func (f Frame) ID() uint64  { return binary.LittleEndian.Uint64(f[8:16]) }
func (f Frame) Reply() bool { return f[16] == 1 }
func (f *Frame) SetReply()  { f[16] = 1 }
func Decode(b []byte) (Frame, bool) {
	var f Frame
	if len(b) != WireSize || !IsMessage(b) {
		return f, false
	}
	copy(f[:], b)
	return f, f.ID() != 0 && f[16] <= 1 && bytes.Equal(f[17:24], make([]byte, 7))
}

func serverPeer(peers device.Peers) device.PeerID {
	var found device.PeerID
	for _, p := range peers.List() {
		if p.Port == "server" {
			if found != "" {
				return ""
			}
			found = p.ID
		}
	}
	return found
}

type Server struct {
	peers         device.Peers
	peer          device.PeerID
	role          control.Role
	input, output Frame
	result        device.SendResult
}

func NewServer(peers device.Peers) *Server { return &Server{peers: peers} }
func (s *Server) Reset() {
	s.peer = ""
	s.role = 0
	s.input = Frame{}
	s.output = Frame{}
	s.result = device.SendInvalid
}
func (s *Server) poll() {
	if s.peer != "" {
		return
	}
	for range 64 {
		message, ok := s.peers.TryReceive()
		if !ok {
			return
		}
		f, valid := Decode(message.Data)
		if !valid || f.Reply() {
			continue
		}
		var role control.Role
		for _, peer := range s.peers.List() {
			if peer.ID != message.From {
				continue
			}
			switch peer.Port {
			case "host":
				role = control.Host
			case "dpu", "dpu-b":
				role = control.DPU
			}
		}
		if role == 0 {
			continue
		}
		s.peer, s.role, s.input, s.output = message.From, role, f, Frame{}
		return
	}
}
func validBAR(offset uint64, size uint32) bool {
	return (size == 1 || size == 2 || size == 4 || size == 8) && offset%uint64(size) == 0 && offset < BARSize && uint64(size) <= BARSize-offset
}
func (s *Server) Read(offset uint64, size uint32) uint64 {
	if !validBAR(offset, size) {
		return 0
	}
	if size == 8 {
		switch offset {
		case Identity:
			return Signature
		case State:
			s.poll()
			if s.peer != "" {
				return 1
			}
			return 0
		case Caller:
			return uint64(s.role)
		case Result:
			return uint64(s.result)
		}
	}
	if offset >= Input && offset+uint64(size) <= Input+WireSize {
		var v uint64
		for i := uint32(0); i < size; i++ {
			v |= uint64(s.input[offset-Input+uint64(i)]) << (8 * i)
		}
		return v
	}
	return 0
}
func (s *Server) Write(offset, value uint64, size uint32) {
	if !validBAR(offset, size) || s.peer == "" {
		return
	}
	if offset == Doorbell && size == 8 && value == 1 {
		f, valid := Decode(s.output[:])
		if !valid || !f.Reply() || f.ID() != s.input.ID() {
			s.result = device.SendInvalid
			return
		}
		s.result = s.peers.TrySend(s.peer, f[:])
		if s.result == device.SendQueued {
			s.peer, s.role = "", 0
		}
		return
	}
	if offset >= Output && offset+uint64(size) <= Output+WireSize {
		for i := uint32(0); i < size; i++ {
			s.output[offset-Output+uint64(i)] = byte((value >> (8 * i)) & 0xff)
		}
	}
}
