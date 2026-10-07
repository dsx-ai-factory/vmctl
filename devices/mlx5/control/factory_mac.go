// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package control

import (
	"context"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"net"
)

func invalidFactoryMAC() error {
	return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "mlx5 factory MAC is invalid", Hint: "set parameters.mac to a nonzero six-byte unicast MAC with space for 256 consecutive addresses"}
}

// ParseFactoryMAC validates the device's entire per-function address range.
func ParseFactoryMAC(value string) ([6]byte, error) {
	var mac [6]byte
	parsed, err := net.ParseMAC(value)
	if err != nil {
		return mac, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "mlx5 factory MAC is invalid", Hint: "set parameters.mac to a six-byte unicast MAC", Cause: err}
	}
	if len(parsed) != len(mac) {
		return mac, invalidFactoryMAC()
	}
	copy(mac[:], parsed)
	if !ValidFactoryMAC(mac) {
		return [6]byte{}, invalidFactoryMAC()
	}
	return mac, nil
}

func ValidFactoryMAC(mac [6]byte) bool {
	if mac == ([6]byte{}) || mac[0]&1 != 0 {
		return false
	}
	last := (Configuration{BaseMAC: mac}).MAC(255)
	// Carry into the next first octet would cross into multicast space.
	return last[0] == mac[0]
}

// ConfigureFactoryMAC applies host configuration at authority startup, before
// publishing a snapshot. vmctl stops all attachments before updating parameters.
// Guest commands cannot write this factory identity.
func (s *Store) ConfigureFactoryMAC(ctx context.Context, mac [6]byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.available(ctx); err != nil {
		return err
	}
	if !ValidFactoryMAC(mac) {
		return invalidFactoryMAC()
	}
	if s.configuration().MAC(0) == mac {
		return nil
	}
	if s.state.Generation >= 1<<63-1 {
		return &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "Device configuration generation is exhausted"}
	}
	next := s.copyState()
	next.BaseMAC = mac
	next.Generation++
	return s.commit(next)
}
