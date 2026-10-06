// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"log"
	"os"

	"github.com/nvidia-dev/vmctl/devices/mlx5"
	"github.com/nvidia-dev/vmctl/devices/mlx5/internal/optionrom"
	"github.com/nvidia-dev/vmctl/pkg/device/native"
)

func setup(s *native.Setup) error {
	if err := optionrom.Attach(s); err != nil {
		return err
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
