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
	// Both test ports exercise the PF in isolation; this is not a DPU endpoint.
	if err := native.RegisterSetup("mlx5-host-test", []string{"host", "unused"}, mlx5.SetupHost); err != nil {
		log.Fatal(err)
	}
}

func main() {
	if err := native.WriteDescriptor(os.Stdout); err != nil {
		log.Fatal(err)
	}
}
