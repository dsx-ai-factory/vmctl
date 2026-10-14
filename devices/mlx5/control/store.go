// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package control

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"maps"
	"os"
	"strings"
	"sync"

	"github.com/nvidia-dev/vmctl/devices/mlx5/internal/limits"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/pkg/device"
)

const StateFile = "firmware.json"
const maxStateBytes = 1 << 20

type persistentState struct {
	ParameterControlled bool    `json:"parameter_controlled,omitempty"`
	BaseMAC             [6]byte `json:"base_mac,omitzero"`
	Version             uint32  `json:"version"`
	DeviceID            uint32  `json:"device_id"`
	Serial              string  `json:"serial"`
	Snapshot
	NV        map[uint32][]byte `json:"nv"`
	Effective PCISettings       `json:"effective"`
	Resets    map[uint64]bool   `json:"resets"`
}

// Store serializes requests from both clients at the server attachment. All
// persistence uses the VMD filesystem. Shared boot initialization is serialized
// by LoadBootConfiguration; the server owns subsequent management writes.
type Store struct {
	mu         sync.Mutex
	filesystem device.FileSystem
	state      persistentState
	closed     bool
	failed     error
}

func stateError(summary, path string, cause error) error {
	fields := []diagnostic.Field(nil)
	if path != "" {
		fields = append(fields, diagnostic.Field{Label: "state file", Value: path})
	}
	return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: summary, Fields: fields, Cause: cause}
}

// Initialize creates the fail-closed creation marker before writing factory
// state. Neither existing state nor an interrupted initialization is replaced.
func Initialize(ctx context.Context, filesystem device.FileSystem, mode Mode) error {
	return InitializeMAC(ctx, filesystem, mode, [6]byte{})
}

// InitializeMAC sets an optional factory MAC once, before any client is ready.
// Zero preserves the legacy generated identity.
func InitializeMAC(ctx context.Context, filesystem device.FileSystem, mode Mode, mac [6]byte) error {
	if mac != ([6]byte{}) && !ValidFactoryMAC(mac) {
		return invalidFactoryMAC()
	}
	if !mode.Valid() {
		return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "Device initialization requires trusted-host or zero-trust mode"}
	}
	if err := ctx.Err(); err != nil {
		return stateError("Cannot initialize device state", StateFile, err)
	}
	if _, err := fs.Stat(filesystem, StateFile); err == nil {
		return stateError("Cannot create device state", StateFile, fs.ErrExist)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return stateError("Cannot inspect device state", StateFile, err)
	}
	// Never mistake a legacy prototype database for a new device.
	if _, err := fs.Stat(filesystem, "firmware.db"); err == nil {
		return stateError("Legacy device state requires explicit migration", "firmware.db", fs.ErrExist)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return stateError("Cannot inspect legacy device state", "firmware.db", err)
	}
	if err := createMarker(filesystem); err != nil {
		return err
	}
	var identity [16]byte
	for binary.LittleEndian.Uint32(identity[:]) == 0 {
		if _, err := rand.Read(identity[:]); err != nil {
			return stateError("Cannot create device identity", StateFile, err)
		}
	}
	state := persistentState{BaseMAC: mac, Version: 3, DeviceID: binary.LittleEndian.Uint32(identity[:]), Serial: "VM" + strings.ToUpper(hex.EncodeToString(identity[4:])), Snapshot: Snapshot{Mode: mode, Generation: 1},
		NV: map[uint32][]byte{}, Effective: PCISettings{SRIOV: true, VFs: 2}, Resets: map[uint64]bool{}}
	return persist(filesystem, state)
}

func createMarker(filesystem device.FileSystem) error {
	file, err := filesystem.OpenFile("initialized", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return stateError("Cannot create device initialization marker", "initialized", err)
	}
	if err := errors.Join(file.Sync(), file.Close()); err != nil {
		return stateError("Cannot persist device initialization marker", "initialized", err)
	}
	if err := filesystem.Sync("."); err != nil {
		return stateError("Cannot persist device initialization directory", ".", err)
	}
	return nil
}

// Open reads an existing snapshot; missing or invalid state never initializes
// factory privileges. The runtime, rather than Store.Close, owns the filesystem.
func Open(ctx context.Context, filesystem device.FileSystem) (*Store, error) {
	if err := ctx.Err(); err != nil {
		return nil, stateError("Cannot open device state", StateFile, err)
	}
	file, err := filesystem.Open(StateFile)
	if err != nil {
		return nil, stateError("Cannot open device state", StateFile, err)
	}
	data, readErr := io.ReadAll(io.LimitReader(file, maxStateBytes+1))
	if err := errors.Join(readErr, file.Close()); err != nil {
		return nil, stateError("Cannot read device state", StateFile, err)
	}
	if len(data) > maxStateBytes {
		return nil, stateError("Device firmware state exceeds its size limit", StateFile, nil)
	}
	var state persistentState
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&state); err != nil {
		return nil, stateError("Cannot decode device state", StateFile, err)
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return nil, stateError("Device firmware state contains trailing data", StateFile, err)
	}
	if err := validateState(state); err != nil {
		return nil, err
	}
	if _, err := fs.Stat(filesystem, "initialized"); errors.Is(err, fs.ErrNotExist) {
		if err := createMarker(filesystem); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, stateError("Cannot inspect device initialization marker", "initialized", err)
	}
	return &Store{filesystem: filesystem, state: state}, nil
}

func validateState(state persistentState) error {
	invalid := (state.BaseMAC != ([6]byte{}) && !ValidFactoryMAC(state.BaseMAC)) || (state.Version != 3 && state.Version != 4) || (state.Version == 4) != state.ParameterControlled || state.DeviceID == 0 || !ValidSerial(state.Serial) || !state.Mode.Valid() || state.Generation == 0 || state.Generation >= 1<<63 ||
		state.NV == nil || state.Resets == nil || state.Effective.VFs > limits.MaxVFs
	for kind, data := range state.NV {
		if !validNVData(kind, data) {
			invalid = true
		}
	}
	if state.ParameterControlled {
		data := state.NV[NVGlobalPCI]
		if len(data) != 12 {
			invalid = true
		} else {
			word := binary.BigEndian.Uint32(data[4:])
			invalid = invalid || state.Effective != (PCISettings{SRIOV: word>>31 != 0, VFs: uint16(word & 0xffff)})
		}
	}
	for token, seen := range state.Resets {
		if token == 0 || !seen {
			invalid = true
		}
	}
	if invalid {
		return &diagnostic.Error{Code: diagnostic.CodeCorrupt, Summary: "Device firmware state is invalid"}
	}
	return nil
}

// persist replaces a complete snapshot only after syncing its contents. An
// acknowledged mutation has also synced the containing directory. A failed
// write is terminal, including an ambiguous failure after rename.
func persist(filesystem device.FileSystem, state persistentState) error {
	if err := validateState(state); err != nil {
		return err
	}
	data, err := json.Marshal(state)
	if err != nil {
		return stateError("Cannot encode device state", StateFile, err)
	}
	if len(data) > maxStateBytes {
		return stateError("Device firmware state exceeds its size limit", StateFile, nil)
	}
	const pending = StateFile + ".pending"
	file, err := filesystem.OpenFile(pending, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return stateError("Cannot stage device state", pending, err)
	}
	n, writeErr := file.Write(data)
	if writeErr == nil && n != len(data) {
		writeErr = io.ErrShortWrite
	}
	if writeErr == nil {
		writeErr = file.Sync()
	}
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return stateError("Cannot persist device state", pending, err)
	}
	if err := filesystem.Rename(pending, StateFile); err != nil {
		return stateError("Cannot replace device state", StateFile, err)
	}
	if err := filesystem.Sync("."); err != nil {
		return stateError("Cannot persist device state directory", ".", err)
	}
	return nil
}

func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	return nil
}

func (s *Store) available(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return stateError("Device state operation was canceled", "", err)
	}
	if s.closed {
		return stateError("Device state is closed", "", fs.ErrClosed)
	}
	return s.failed
}

func (s *Store) copyState() persistentState {
	next := s.state
	next.NV = maps.Clone(next.NV)
	next.Resets = maps.Clone(next.Resets)
	return next
}

func (s *Store) commit(next persistentState) error {
	if err := persist(s.filesystem, next); err != nil {
		s.failed = err
		return err
	}
	s.state = next
	return nil
}

func (s *Store) Query(ctx context.Context) (Snapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.available(ctx); err != nil {
		return Snapshot{}, err
	}
	return s.state.Snapshot, nil
}

// Handle obtains the role from authenticated peer membership, never the request.
// Permission and generation checks share the same lock as durable persistence.
func (s *Store) Handle(ctx context.Context, role Role, request Request) (Response, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.available(ctx); err != nil {
		return Response{}, err
	}
	return s.handle(role, request)
}

func (s *Store) handle(role Role, request Request) (Response, error) {
	response := Response{Operation: request.Operation, ID: request.ID, Status: Invalid}
	encoded := request.Encode()
	if _, valid := DecodeRequest(encoded[:]); !valid || (role != Host && role != DPU) {
		return response, nil
	}
	response.Snapshot = s.state.Snapshot
	if request.Operation == QueryMode {
		response.Status = OK
		return response, nil
	}
	if role == Host && s.state.Mode == ZeroTrust {
		response.Status = Denied
		return response, nil
	}
	if request.Generation != s.state.Generation {
		response.Status = Conflict
		return response, nil
	}
	if s.state.ParameterControlled {
		response.Status = Denied
		if request.Mode == s.state.Mode {
			response.Status = OK
		}
		return response, nil
	}
	next := s.copyState()
	next.Mode, next.Generation = request.Mode, next.Generation+1
	if err := s.commit(next); err != nil {
		return Response{}, err
	}
	response.Status, response.Snapshot = OK, next.Snapshot
	return response, nil
}
