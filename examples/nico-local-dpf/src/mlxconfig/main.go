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

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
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
	if len(args) == 4 && args[0] == "-d" && args[2] == "q" && args[3] == "INTERNAL_CPU_MODEL" {
		return queryCPUMode(args[1], output, getenv)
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
	if err := os.MkdirAll(filepath.Join(directory, "nvconfig"), 0o755); err != nil { // #nosec G301 -- Firmware state is public device-discovery data in a root-writable directory.
		return fmt.Errorf("create modeled NVConfig state directory: %w", err)
	}
	device := strings.NewReplacer(":", "_", ".", "_").Replace(args[1])
	if err := os.WriteFile(filepath.Join(directory, "nvconfig", device), []byte(operation+"\n"), 0o644); err != nil { // #nosec G306,G703 -- The privileged CLI selects the device; all dots are replaced so parent traversal is impossible, and state is public read-only data.
		return fmt.Errorf("record modeled NVConfig state: %w", err)
	}
	return nil
}

// DPF configures NVConfig by PCI address, while node-problem-detector queries
// the same modeled device through its MST alias. Read the configuration DPF
// actually wrote; an absent or invalid value must not become healthy output.
func queryCPUMode(device string, output *os.File, getenv func(string) string) error {
	// NPD expands this pattern in its container before nsenter switches to the
	// host mount namespace. Our MST alias is a modeled file, not a kernel device
	// mirrored into privileged containers, so resolve an unexpanded query here.
	if device == "/dev/mst/mt*_pciconf0" {
		resolved, err := resolveMSTQuery(getenv)
		if err != nil {
			return err
		}
		device = resolved
	}
	if device != "0000:03:00.0" && device != "/dev/mst/mt41692_pciconf0" {
		return fmt.Errorf("unsupported modeled firmware device %q", device)
	}
	directory := getenv("NICO_LOCAL_HARDWARE_STATE_DIR")
	if directory == "" {
		directory = "/var/lib/nico-local/hardware"
	}
	config, err := os.ReadFile(filepath.Join(directory, "nvconfig", "0000_03_00_0")) // #nosec G304 -- The state directory is selected by the privileged service and the PCI state filename is fixed.
	if err != nil {
		return fmt.Errorf("read modeled NVConfig for CPU mode: %w", err)
	}
	value := ""
	for _, field := range strings.Fields(string(config)) {
		if strings.HasPrefix(field, "INTERNAL_CPU_MODEL=") {
			value = strings.TrimPrefix(field, "INTERNAL_CPU_MODEL=")
		}
	}
	var mode string
	switch value {
	case "1":
		mode = "EMBEDDED_CPU(1)"
	case "0":
		mode = "SEPARATED_HOST(0)"
	default:
		return fmt.Errorf("modeled INTERNAL_CPU_MODEL is missing or unsupported: %q", value)
	}
	if _, err := fmt.Fprintf(output, "Configurations: Next Boot\nINTERNAL_CPU_MODEL %s\n", mode); err != nil {
		return fmt.Errorf("write modeled CPU mode query: %w", err)
	}
	return nil
}

func resolveMSTQuery(getenv func(string) string) (string, error) {
	root := getenv("NICO_LOCAL_HARDWARE_MST_ROOT")
	if root == "" {
		root = "/dev/mst"
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return "", &diagnostic.Error{
			Code: diagnostic.CodeUnavailable, Summary: "Cannot inspect modeled MST devices",
			Fields: []diagnostic.Field{{Label: "expected directory", Value: root}}, Cause: err,
		}
	}
	var matches []string
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasPrefix(entry.Name(), "mt") && strings.HasSuffix(entry.Name(), "_pciconf0") {
			matches = append(matches, entry.Name())
		}
	}
	if len(matches) != 1 || matches[0] != "mt41692_pciconf0" {
		return "", &diagnostic.Error{
			Code: diagnostic.CodeInvalidInput, Summary: "MST query requires exactly one supported modeled device",
			Fields: []diagnostic.Field{
				{Label: "expected device", Value: filepath.Join(root, "mt41692_pciconf0")},
				{Label: "matching device count", Value: fmt.Sprint(len(matches))},
				{Label: "matching devices", Value: strings.Join(matches, ", ")},
			},
		}
	}
	return "/dev/mst/" + matches[0], nil
}
