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
	if err := run(os.Args[1:], os.Stdout, os.Getenv, os.ReadFile); err != nil {
		log.Printf("flint: %v", err)
		os.Exit(1)
	}
}

func run(args []string, output io.Writer, getenv func(string) string, readFile func(string) ([]byte, error)) error {
	if !isQuery(args) {
		return errors.New("only 'flint -d DEVICE q full' is supported by the virtual firmware")
	}
	factoryMAC := getenv("DPU_FACTORY_MAC")
	if factoryMAC == "" {
		serial, err := readFile("/sys/class/dmi/id/product_serial")
		if err != nil {
			return fmt.Errorf("read DPU product serial: %w", err)
		}
		factoryMAC, err = macFromSerial(strings.TrimSpace(string(serial)))
		if err != nil {
			return err
		}
	}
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
	return len(args) == 4 && args[0] == "-d" && args[1] != "" && args[2] == "q" && args[3] == "full"
}

func macFromSerial(serial string) (string, error) {
	serial = strings.TrimPrefix(serial, "MT")
	if len(serial) != 12 {
		return "", fmt.Errorf("DPU product serial %q does not encode a factory MAC", serial)
	}
	decoded, err := hex.DecodeString(serial)
	if err != nil {
		return "", fmt.Errorf("decode DPU product serial %q: %w", serial, err)
	}
	return net.HardwareAddr(decoded).String(), nil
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
