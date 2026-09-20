// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// mlxprivhost models the BlueField firmware privilege-mode command.
package main

import (
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
)

func main() {
	if err := run(os.Args[1:], os.Getenv); err != nil {
		log.Printf("mlxprivhost: %v", err)
		os.Exit(1)
	}
}

func run(args []string, getenv func(string) string) error {
	if len(args) < 3 || args[0] != "-d" || args[1] == "" {
		return errors.New("usage: mlxprivhost -d DEVICE p | r --disable_rshim --disable_tracer --disable_counter_rd --disable_port_owner")
	}
	mode := ""
	switch {
	case len(args) == 3 && args[2] == "p":
		mode = "dpu"
	case len(args) == 7 && args[2] == "r" && strings.Join(args[3:], " ") == "--disable_rshim --disable_tracer --disable_counter_rd --disable_port_owner":
		mode = "zero-trust"
	default:
		return errors.New("unsupported virtual DPU privilege-mode operation")
	}
	stateDirectory := getenv("NICO_LOCAL_HARDWARE_STATE_DIR")
	if stateDirectory == "" {
		stateDirectory = "/var/lib/nico-local/hardware"
	}
	if err := os.MkdirAll(stateDirectory, 0o755); err != nil { // #nosec G301 -- Firmware mode is public device-discovery data in a root-writable directory.
		return fmt.Errorf("create modeled firmware state directory: %w", err)
	}
	if err := os.WriteFile(filepath.Join(stateDirectory, "privilege-mode"), []byte(mode+"\n"), 0o644); err != nil { // #nosec G306 -- The fixed privilege-mode file is public hardware state; only root can write it.
		return fmt.Errorf("record modeled privilege mode: %w", err)
	}
	return nil
}
