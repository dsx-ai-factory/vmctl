// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"embed"
	"fmt"
	"log"
	"os"

	"github.com/nvidia-dev/vmctl/devices/mlx5"
	"github.com/nvidia-dev/vmctl/pkg/device/native"
)

// ROMs are built from pinned upstream iPXE source by build-rom.sh. Only the
// host port offers a driver; DPU/server ports retain their Linux-only setup.
//
//go:embed rom/*
var romFiles embed.FS

func setup(s *native.Setup) error {
	if s.Port() == "host" {
		rom, err := romFiles.ReadFile("rom/15b3a2d6.efirom")
		if err != nil {
			return fmt.Errorf("mlx5 UEFI ROM is unavailable; run cmd/mlx5-device-uefi/build-rom.sh before building the device: %w", err)
		}
		if err := s.PCIOptionROM(rom); err != nil {
			return err
		}
	}
	return mlx5.Setup(s)
}

func init() {
	if err := native.RegisterSetup("mlx5-uefi", []string{"host", "dpu", "server", "dpu-b"}, setup); err != nil {
		log.Fatal(err)
	}
}

func main() {
	if err := native.WriteDescriptor(os.Stdout); err != nil {
		log.Fatal(err)
	}
}
