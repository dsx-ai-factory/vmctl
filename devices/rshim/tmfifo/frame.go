// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package tmfifo encodes the byte stream shared by RShim console and Ethernet.
// The packed 8-byte header and control checksum follow upstream rshim.h at
// revision 3635c268efac78e2d62e0e874fb8c9ef3f5bfc0d. Payload length is big endian;
// FIFO words are little endian. Frames are padded to whole words.
package tmfifo

import (
	"encoding/binary"
	"errors"
	"fmt"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
)

const (
	Network        byte = 1
	Console        byte = 3
	VLAN           byte = 0xfb
	PXE            byte = 0xfc
	ControlRequest byte = 0xfd
	MACFirst       byte = 0xfe
	MACLast        byte = 0xff
	MaxPayload          = 65535
)

var ErrFrame = errors.New("invalid TMFIFO frame")

type Frame struct {
	Type    byte
	Control [4]byte
	Payload []byte
}

func invalid(kind byte, length int, detail string) error {
	return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "RShim TMFIFO frame is invalid", Fields: []diagnostic.Field{
		{Label: "type", Value: fmt.Sprintf("0x%02x", kind)},
		{Label: "payload bytes", Value: fmt.Sprint(length)},
		{Label: "condition", Value: detail},
	}, Cause: ErrFrame}
}

func valid(kind byte, length int) error {
	if length > MaxPayload {
		return invalid(kind, length, "payload exceeds 65535 bytes")
	}
	if kind == Network || kind == Console {
		return nil
	}
	if kind < VLAN {
		return invalid(kind, length, "unsupported message type")
	}
	if length != 0 {
		return invalid(kind, length, "control messages must have no payload")
	}
	return nil
}

func Encode(frame Frame) ([]uint64, error) {
	if err := valid(frame.Type, len(frame.Payload)); err != nil {
		return nil, err
	}
	var header [8]byte
	header[0] = frame.Type
	binary.BigEndian.PutUint16(header[1:3], uint16(len(frame.Payload))) // #nosec G115 -- valid above limits the nonnegative payload length to 65535 bytes.
	copy(header[3:7], frame.Control[:])
	for _, value := range header[:7] {
		header[7] -= value
	}
	words := make([]uint64, 1+(len(frame.Payload)+7)/8)
	words[0] = binary.LittleEndian.Uint64(header[:])
	for i := 1; i < len(words); i++ {
		var data [8]byte
		copy(data[:], frame.Payload[(i-1)*8:min(i*8, len(frame.Payload))])
		words[i] = binary.LittleEndian.Uint64(data[:])
	}
	return words, nil
}

// Decoder retains at most one frame (65535 payload bytes). Callers bound their
// output queues and stop feeding when their destination cannot accept a frame.
// A malformed header resets the decoder; payload words are never reinterpreted
// as headers until the caller deliberately resets the transport session.
type Decoder struct {
	frame  *Frame
	used   int
	failed error
}

func (d *Decoder) Reset() { d.frame, d.used, d.failed = nil, 0, nil }

// Feed accepts one hardware FIFO word. A nil frame means more payload is needed.
// Returned payload storage belongs to the caller and is not reused.
func (d *Decoder) Feed(word uint64) (*Frame, error) {
	if d.failed != nil {
		return nil, d.failed
	}
	var data [8]byte
	binary.LittleEndian.PutUint64(data[:], word)
	if d.frame == nil {
		kind, length := data[0], int(binary.BigEndian.Uint16(data[1:3]))
		if err := valid(kind, length); err != nil {
			d.failed = err
			return nil, err
		}
		// The Linux driver and older daemons use a zero checksum byte. A
		// nonzero checksum must make the entire header sum to zero.
		if data[7] != 0 {
			var sum byte
			for _, value := range data {
				sum += value
			}
			if sum != 0 {
				d.failed = invalid(kind, length, "header checksum mismatch")
				return nil, d.failed
			}
		}
		d.frame = &Frame{Type: kind, Payload: make([]byte, length)}
		copy(d.frame.Control[:], data[3:7])
	} else {
		d.used += copy(d.frame.Payload[d.used:], data[:])
	}
	if d.used != len(d.frame.Payload) {
		return nil, nil
	}
	frame := d.frame
	d.frame, d.used = nil, 0
	return frame, nil
}
