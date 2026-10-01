// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"log"
	"os"

	"github.com/nvidia-dev/vmctl/devices/mlx5"
	"github.com/nvidia-dev/vmctl/pkg/device/native"
)

func init() {
	// Exercises Setup's dispatch for the DPU's second physical port through the
	// real production entry point, in isolation from the "dpu"/"host"/"server"
	// attachments.
	if err := native.RegisterSetup("mlx5-dpu-b-test", []string{"dpu-b"}, mlx5.Setup); err != nil {
		log.Fatal(err)
	}
}

func main() {
	if err := native.WriteDescriptor(os.Stdout); err != nil {
		log.Fatal(err)
	}
}
