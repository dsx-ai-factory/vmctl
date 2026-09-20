// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package hardwarestate stores the observable state of the example's modeled
// BlueField firmware interfaces.
package hardwarestate

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

const DefaultDirectory = "/var/lib/nico-local/hardware"

type SF struct {
	Key     string `json:"key"`
	Netdev  string `json:"netdev"`
	AuxDev  string `json:"aux_dev"`
	Device  string `json:"device"`
	Number  int    `json:"sfnum"`
	Trusted bool   `json:"trusted"`
}

func LoadSFs(directory string) ([]SF, error) {
	contents, err := os.ReadFile(filepath.Join(directory, "sfs.json")) // #nosec G304 -- The privileged service selects the hardware-state directory; sfs.json is a fixed filename.
	if os.IsNotExist(err) {
		return []SF{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read modeled SF state: %w", err)
	}
	var state []SF
	if err := json.Unmarshal(contents, &state); err != nil {
		return nil, fmt.Errorf("decode modeled SF state: %w", err)
	}
	return state, nil
}

func SaveSFs(directory string, state []SF) error {
	if err := os.MkdirAll(directory, 0o755); err != nil { // #nosec G301 -- Hardware inventory is public device-discovery data; only root can modify the directory.
		return fmt.Errorf("create modeled hardware state directory: %w", err)
	}
	contents, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return fmt.Errorf("encode modeled SF state: %w", err)
	}
	temporary, err := os.CreateTemp(directory, ".sfs.*")
	if err != nil {
		return fmt.Errorf("create temporary modeled SF state: %w", err)
	}
	temporaryName := temporary.Name()
	defer func() {
		if removeErr := os.Remove(temporaryName); removeErr != nil && !os.IsNotExist(removeErr) {
			fmt.Fprintf(os.Stderr, "warning: remove temporary modeled SF state: %v\n", removeErr)
		}
	}()
	if err := temporary.Chmod(0o644); err != nil {
		if closeErr := temporary.Close(); closeErr != nil {
			fmt.Fprintf(os.Stderr, "warning: close temporary modeled SF state: %v\n", closeErr)
		}
		return fmt.Errorf("set modeled SF state permissions: %w", err)
	}
	if _, err := temporary.Write(append(contents, '\n')); err != nil {
		if closeErr := temporary.Close(); closeErr != nil {
			fmt.Fprintf(os.Stderr, "warning: close temporary modeled SF state: %v\n", closeErr)
		}
		return fmt.Errorf("write modeled SF state: %w", err)
	}
	if err := temporary.Sync(); err != nil {
		if closeErr := temporary.Close(); closeErr != nil {
			fmt.Fprintf(os.Stderr, "warning: close temporary modeled SF state: %v\n", closeErr)
		}
		return fmt.Errorf("sync modeled SF state: %w", err)
	}
	if err := temporary.Close(); err != nil {
		return fmt.Errorf("close modeled SF state: %w", err)
	}
	if err := os.Rename(temporaryName, filepath.Join(directory, "sfs.json")); err != nil {
		return fmt.Errorf("publish modeled SF state: %w", err)
	}
	return nil
}

func SFByKey(state []SF, key string) (SF, bool) {
	for _, sf := range state {
		if sf.Key == key {
			return sf, true
		}
	}
	return SF{}, false
}

func SFByNumber(state []SF, number int) (SF, bool) {
	for _, sf := range state {
		if sf.Number == number {
			return sf, true
		}
	}
	return SF{}, false
}
