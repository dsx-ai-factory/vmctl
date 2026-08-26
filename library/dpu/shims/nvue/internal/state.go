// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nvue

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// Store persists the last applied dataplane projection.
type Store struct {
	path string
}

// NewStore returns a projection store backed by path.
func NewStore(path string) *Store {
	return &Store{path: path}
}

// Load reads and validates the stored projection.
func (s *Store) Load() (*Projection, bool, error) {
	data, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("read shim projection: %w", err)
	}
	var projection *Projection
	if err := json.Unmarshal(data, &projection); err != nil {
		return nil, false, fmt.Errorf("decode shim projection: %w", err)
	}
	if projection != nil && projection.VNI <= 0 {
		return nil, false, fmt.Errorf("decode shim projection: VNI must be positive")
	}
	return projection, true, nil
}

// Save atomically replaces the stored projection.
func (s *Store) Save(projection *Projection) error {
	data, err := json.Marshal(projection)
	if err != nil {
		return fmt.Errorf("encode shim projection: %w", err)
	}
	data = append(data, '\n')
	return writeAtomic(s.path, data, 0o600)
}

func writeAtomic(path string, data []byte, mode os.FileMode) (result error) {
	directory := filepath.Dir(path)
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return fmt.Errorf("create directory %s: %w", directory, err)
	}
	temporary, err := os.CreateTemp(directory, ".nico-hardware-shim-*")
	if err != nil {
		return fmt.Errorf("create temporary file for %s: %w", path, err)
	}
	temporaryName := temporary.Name()
	closed := false
	defer func() {
		if !closed {
			if closeErr := temporary.Close(); closeErr != nil {
				result = errors.Join(result, fmt.Errorf("close temporary file for %s: %w", path, closeErr))
			}
		}
		if removeErr := os.Remove(temporaryName); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
			result = errors.Join(result, fmt.Errorf("remove temporary file for %s: %w", path, removeErr))
		}
	}()
	if err := temporary.Chmod(mode); err != nil {
		return fmt.Errorf("set mode on temporary file for %s: %w", path, err)
	}
	if _, err := temporary.Write(data); err != nil {
		return fmt.Errorf("write temporary file for %s: %w", path, err)
	}
	closed = true
	if err := temporary.Close(); err != nil {
		return fmt.Errorf("close temporary file for %s: %w", path, err)
	}
	if err := os.Rename(temporaryName, path); err != nil {
		return fmt.Errorf("replace %s: %w", path, err)
	}
	return nil
}
