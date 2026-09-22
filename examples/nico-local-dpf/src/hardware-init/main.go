// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// hardware-init publishes the board inventory alias; kernel sysfs stays native.
package main

import (
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"log"
	"net"
	"os"
	"path/filepath"
	"strings"
)

func main() {
	if err := run(os.Getenv); err != nil {
		log.Printf("hardware-init: %v", err)
		os.Exit(1)
	}
}

func run(getenv func(string) string) error {
	if _, err := os.Stat("/sys/class/net/p0"); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "Cannot inspect the DPU uplink", Cause: err}
	}
	mstRoot := getenv("NICO_LOCAL_HARDWARE_MST_ROOT")
	if mstRoot == "" {
		mstRoot = "/dev/mst"
	}
	return createMSTDevice(mstRoot, getenv("DPU_FACTORY_MAC"))
}

// createMSTDevice supplies only the board inventory alias consumed by flint.
// MFT command adapters resolve this alias to the real client PCI BDF.
func createMSTDevice(root, factoryMAC string) error {
	mac, err := net.ParseMAC(strings.TrimSpace(factoryMAC))
	if err != nil || len(mac) != 6 {
		return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "DPU factory MAC is invalid", Cause: err}
	}
	if err := os.MkdirAll(root, 0755); err != nil {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "Cannot create board inventory directory", Cause: err}
	}
	if err := os.WriteFile(filepath.Join(root, "mt41692_pciconf0"), []byte(mac.String()+"\n"), 0600); err != nil {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "Cannot publish board inventory", Cause: err}
	}
	return nil
}
