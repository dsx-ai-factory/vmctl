// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// mlxconfig models the nonvolatile firmware configuration command used by DPF.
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
	if err := run(os.Args[1:], os.Stdout, os.Getenv); err != nil {
		log.Printf("mlxconfig: %v", err)
		os.Exit(1)
	}
}

func run(args []string, output *os.File, getenv func(string) string) error {
	if len(args) == 1 && args[0] == "--version" {
		if _, err := fmt.Fprintln(output, "mlxconfig, mft 4.36.0-95"); err != nil {
			return fmt.Errorf("write mlxconfig version: %w", err)
		}
		return nil
	}
	if len(args) < 4 || args[0] != "-d" || args[1] == "" || args[2] != "-y" {
		return errors.New("unsupported virtual firmware configuration operation")
	}
	operation := strings.Join(args[3:], " ")
	if operation != "reset" && !strings.HasPrefix(operation, "set ") && !strings.HasPrefix(operation, "--with_default set ") {
		return errors.New("unsupported virtual firmware configuration operation")
	}
	directory := getenv("NICO_LOCAL_HARDWARE_STATE_DIR")
	if directory == "" {
		directory = "/var/lib/nico-local/hardware"
	}
	if err := os.MkdirAll(filepath.Join(directory, "nvconfig"), 0o755); err != nil {
		return fmt.Errorf("create modeled NVConfig state directory: %w", err)
	}
	device := strings.NewReplacer(":", "_", ".", "_").Replace(args[1])
	if err := os.WriteFile(filepath.Join(directory, "nvconfig", device), []byte(operation+"\n"), 0o644); err != nil {
		return fmt.Errorf("record modeled NVConfig state: %w", err)
	}
	return nil
}
