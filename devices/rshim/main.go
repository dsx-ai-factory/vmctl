// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// The device entrypoint only registers its model with vmctl's native bootstrap.
package main

import (
	"log"

	"github.com/nvidia-dev/vmctl/devices/rshim/model"
	"github.com/nvidia-dev/vmctl/pkg/device/native"
)

func init() {
	if err := native.Register(model.New); err != nil {
		log.Fatal(err)
	}
}

func main() {}
