// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package control defines the standalone device's firmware control protocol.
// Caller identity is supplied by an attachment, never by request bytes.
package control

import "encoding/binary"

type Role uint64

const (
	Host Role = 1
	DPU  Role = 2
)

type Mode uint32

const (
	TrustedHost Mode = 1
	ZeroTrust   Mode = 2
)

func (m Mode) Valid() bool { return m == TrustedHost || m == ZeroTrust }

func (m Mode) String() string {
	switch m {
	case TrustedHost:
		return "trusted-host"
	case ZeroTrust:
		return "zero-trust"
	default:
		return "invalid"
	}
}

type Operation uint16

const (
	QueryMode Operation = 1
	SetMode   Operation = 2
)

type Status uint32

const (
	OK Status = iota
	Denied
	Conflict
	Invalid
	Unavailable
)

const WireSize = 32

type Snapshot struct {
	Generation uint64 `json:"generation"`
	Mode       Mode   `json:"mode"`
}

type Request struct {
	Operation  Operation
	ID         uint64
	Generation uint64
	Mode       Mode
}

type Response struct {
	Operation Operation
	ID        uint64
	Status    Status
	Snapshot
}

func (r Request) Encode() [WireSize]byte {
	var b [WireSize]byte
	binary.LittleEndian.PutUint16(b[:2], 1)
	binary.LittleEndian.PutUint16(b[2:4], uint16(r.Operation))
	binary.LittleEndian.PutUint64(b[8:16], r.ID)
	binary.LittleEndian.PutUint64(b[16:24], r.Generation)
	binary.LittleEndian.PutUint32(b[24:28], uint32(r.Mode))
	return b
}

// DecodeRequest validates all fields, including reserved bytes. Invalid guest
// commands are protocol outcomes, not failures of the backend process.
func DecodeRequest(b []byte) (Request, bool) {
	if len(b) != WireSize {
		return Request{}, false
	}
	r := Request{Operation: Operation(binary.LittleEndian.Uint16(b[2:4])), ID: binary.LittleEndian.Uint64(b[8:16]),
		Generation: binary.LittleEndian.Uint64(b[16:24]), Mode: Mode(binary.LittleEndian.Uint32(b[24:28]))}
	valid := binary.LittleEndian.Uint16(b[:2]) == 1 && binary.LittleEndian.Uint32(b[4:8]) == 0 && binary.LittleEndian.Uint32(b[28:]) == 0 && r.ID != 0
	switch r.Operation {
	case QueryMode:
		valid = valid && r.Generation == 0 && r.Mode == 0
	case SetMode:
		valid = valid && r.Generation > 0 && r.Generation < 1<<63-1 && r.Mode.Valid()
	default:
		valid = false
	}
	return r, valid
}

func (r Response) Encode() [WireSize]byte {
	b := (Request{Operation: r.Operation, ID: r.ID, Generation: r.Generation, Mode: r.Mode}).Encode()
	binary.LittleEndian.PutUint32(b[4:8], uint32(r.Status))
	return b
}

func DecodeResponse(b []byte) (Response, bool) {
	if len(b) != WireSize {
		return Response{}, false
	}
	r := Response{Operation: Operation(binary.LittleEndian.Uint16(b[2:4])), ID: binary.LittleEndian.Uint64(b[8:16]),
		Status: Status(binary.LittleEndian.Uint32(b[4:8])), Snapshot: Snapshot{
			Generation: binary.LittleEndian.Uint64(b[16:24]), Mode: Mode(binary.LittleEndian.Uint32(b[24:28])),
		}}
	valid := binary.LittleEndian.Uint16(b[:2]) == 1 && binary.LittleEndian.Uint32(b[28:]) == 0 && r.ID != 0 && r.Status <= Unavailable
	if r.Status == OK || r.Status == Denied || r.Status == Conflict {
		valid = valid && r.Generation > 0 && r.Generation < 1<<63 && r.Mode.Valid()
	}
	return r, valid
}
