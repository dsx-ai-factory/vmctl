// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// flint models the firmware VPD query that NICo performs on BlueField hardware.
package main

import (
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"strings"
)

const (
	model      = "BlueField-3 DPU"
	nicVersion = "32.47.2682"
)

func main() {
	if err := run(os.Args[1:], os.Stdout, os.ReadFile); err != nil {
		log.Printf("flint: %v", err)
		os.Exit(1)
	}
}

func run(args []string, output io.Writer, readFile func(string) ([]byte, error)) error {
	if !isQuery(args) {
		return errors.New("only 'flint -d <modeled MST device> q full' is supported by the virtual firmware")
	}
	statePath := args[1]
	if args[1] == "/dev/mst/mt41686_pciconf0" {
		// Factory identity is fixed by the lab, independently of the live
		// uplink address programmed by the driver or network controller.
		statePath = "/run/udev/nico-local/factory-mac"
	}
	firmwareState, err := readFile(statePath)
	if err != nil {
		return fmt.Errorf("read modeled MST firmware state: %w", err)
	}
	factoryMAC := strings.TrimSpace(string(firmwareState))
	report, err := query(factoryMAC)
	if err != nil {
		return err
	}
	if _, err := io.WriteString(output, report); err != nil {
		return fmt.Errorf("write firmware VPD report: %w", err)
	}
	return nil
}

func isQuery(args []string) bool {
	return len(args) == 4 && args[0] == "-d" && (args[1] == "/dev/mst/mt41692_pciconf0" || args[1] == "/dev/mst/mt41686_pciconf0") && args[2] == "q" && args[3] == "full"
}

func query(factoryMAC string) (string, error) {
	mac, err := net.ParseMAC(factoryMAC)
	if err != nil || len(mac) != 6 {
		return "", fmt.Errorf("invalid DPU factory MAC %q", factoryMAC)
	}
	return fmt.Sprintf(
		"FW Version: %s\nFW Release Date: 2026-01-01\nPart Number: VM-NICO-DPU\nDescription: %s\nProduct Version: %s\nBase MAC: %s 1\n",
		nicVersion, model, model, hex.EncodeToString(mac),
	), nil
}
