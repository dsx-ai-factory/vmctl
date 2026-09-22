// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// flint models the firmware VPD query that NICo performs on BlueField hardware.
package main

import (
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
)

const (
	model      = "BlueField-3 DPU"
	nicVersion = "32.47.2682"
)

func main() {
	if err := run(os.Args[1:], os.Stdout, os.ReadFile); err != nil {
		if _, writeErr := fmt.Fprintln(os.Stderr, err); writeErr != nil {
			panic(errors.Join(err, writeErr))
		}
		os.Exit(1)
	}
}

func run(args []string, output io.Writer, readFile func(string) ([]byte, error)) error {
	if !isQuery(args) {
		return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "Unsupported board inventory operation", Hint: "use flint -d /dev/mst/mt41692_pciconf0 q full"}
	}
	firmwareState, err := readFile(args[1])
	if err != nil {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "Cannot read board inventory", Cause: err}
	}
	factoryMAC := strings.TrimSpace(string(firmwareState))
	report, err := query(factoryMAC)
	if err != nil {
		return err
	}
	if _, err := io.WriteString(output, report); err != nil {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "Cannot write board inventory", Cause: err}
	}
	return nil
}

func isQuery(args []string) bool {
	return len(args) == 4 && args[0] == "-d" && args[1] == "/dev/mst/mt41692_pciconf0" && args[2] == "q" && args[3] == "full"
}

func query(factoryMAC string) (string, error) {
	mac, err := net.ParseMAC(factoryMAC)
	if err != nil || len(mac) != 6 {
		return "", &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "DPU factory MAC is invalid", Cause: err}
	}
	return fmt.Sprintf(
		"FW Version: %s\nFW Release Date: 2026-01-01\nPart Number: VM-NICO-DPU\nDescription: %s\nProduct Version: %s\nBase MAC: %s 1\n",
		nicVersion, model, model, hex.EncodeToString(mac),
	), nil
}
