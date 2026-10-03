// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package optionrom shares the ARM64 boot driver between mlx5 entrypoints.
package optionrom

import (
	"embed"
	"io/fs"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/pkg/device/native"
)

//go:embed rom/*
var files embed.FS

// Attach declares the pinned iPXE ROM on the host function only. A missing
// generated ROM fails the build's descriptor step instead of disabling boot.
func Attach(s *native.Setup) error {
	if s.Port() != "host" {
		return nil
	}
	image, err := load(files)
	if err != nil {
		return err
	}
	return s.PCIOptionROM(image)
}

func load(source fs.FS) ([]byte, error) {
	image, err := fs.ReadFile(source, "rom/15b3a2dc.efirom")
	if err != nil {
		return nil, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "mlx5 UEFI ROM is unavailable", Hint: "run devices/mlx5/cmd/mlx5-device-uefi/build-rom.sh before building the device", Cause: err}
	}
	return image, nil
}
