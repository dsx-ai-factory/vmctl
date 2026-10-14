// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"log"
	"os"

	"github.com/nvidia-dev/vmctl/devices/mlx5"
	"github.com/nvidia-dev/vmctl/pkg/device/native"
)

// Exercise production direct-authority setup without the optional boot ROM.
func init() {
	if err := native.RegisterSetup("mlx5-direct-test", []string{"host", "dpu", "dpu-b"}, mlx5.SetupDirect); err != nil {
		log.Fatal(err)
	}
}

func main() {
	if err := native.WriteDescriptor(os.Stdout); err != nil {
		log.Fatal(err)
	}
}
