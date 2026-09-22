// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mftadapter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/nvidia-dev/vmctl/devices/mlx5/control"
	"github.com/nvidia-dev/vmctl/internal/subprocess"
)

func Main(tool string) {
	b := backend{
		resolve:       func(device string) (string, error) { return resolveDevice(device, "/sys/bus/pci/devices") },
		vendor:        func(tool string, args []string) ([]byte, error) { return command("/usr/bin/"+tool, args) },
		configuration: readConfiguration,
	}
	if err := run(tool, os.Args[1:], os.Stdout, b); err != nil {
		if _, writeErr := fmt.Fprintln(os.Stderr, err); writeErr != nil {
			panic(errors.Join(err, writeErr))
		}
		os.Exit(1)
	}
}

func command(executable string, args []string) ([]byte, error) {
	output, err := subprocess.Output(context.Background(), subprocess.Spec{
		Operation: "run lab MFT command", Executable: executable, Arguments: args, CaptureOutput: true,
	})
	if err != nil {
		return nil, unavailable("MFT command failed", err)
	}
	return output, nil
}

func readConfiguration() (control.Configuration, error) {
	var c control.Configuration
	root := "/sys/bus/pci/devices"
	entries, err := os.ReadDir(root)
	if err != nil {
		return c, unavailable("Cannot inspect mlx5 server attachment", err)
	}
	resource := ""
	for _, entry := range entries {
		dir := filepath.Join(root, entry.Name())
		vendor, err := os.ReadFile(filepath.Join(dir, "vendor"))
		if err != nil {
			return c, unavailable("Cannot read PCI vendor", err)
		}
		if strings.TrimSpace(string(vendor)) != "0x1234" {
			continue
		}
		device, err := os.ReadFile(filepath.Join(dir, "device"))
		if err != nil {
			return c, unavailable("Cannot read PCI device", err)
		}
		if strings.TrimSpace(string(device)) != "0x11f2" {
			continue
		}
		if resource != "" {
			return c, invalid("Multiple mlx5 server attachments found")
		}
		resource = filepath.Join(dir, "resource0")
	}
	if resource == "" {
		return c, invalid("The mlx5 server attachment is missing")
	}
	output, err := command("/usr/local/libexec/nico-local-mlx5-dpf", []string{"query", "--bar", resource})
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal(output, &c); err != nil {
		return c, unavailable("Cannot decode mlx5 device configuration", err)
	}
	if c.DeviceID == 0 {
		return c, invalid("Device configuration has no mlx5 identity")
	}
	return c, nil
}
