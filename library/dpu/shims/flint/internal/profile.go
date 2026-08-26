// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package flint defines the minimal BlueField-3 VPD reported by nico-flint.
package flint

import (
	"encoding/hex"
	"fmt"
	"net"
)

const (
	Model      = "BlueField-3 DPU"
	NICVersion = "32.47.2682"
)

// Query returns the minimal BlueField VPD report consumed by NICo Scout.
func Query(factoryMAC string) (string, error) {
	mac, err := net.ParseMAC(factoryMAC)
	if err != nil || len(mac) != 6 {
		return "", fmt.Errorf("invalid DPU factory MAC %q", factoryMAC)
	}
	return fmt.Sprintf(
		"FW Version: %s\nFW Release Date: 2026-01-01\nPart Number: VM-NICO-DPU\nDescription: %s\nProduct Version: %s\nBase MAC: %s 1\n",
		NICVersion, Model, Model, hex.EncodeToString(mac),
	), nil
}
