// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// hardware-init verifies the kernel-owned mlx5 uplinks used by DPF.
package main

import (
	"fmt"
	"log"
	"os"
	"path/filepath"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
)

func main() {
	if err := run("/sys/class/net"); err != nil {
		log.Print(err)
		os.Exit(1)
	}
}

func run(root string) error {
	for _, name := range []string{"p0", "p1"} {
		path := filepath.Join(root, name, "device/driver")
		driver, err := filepath.EvalSymlinks(path)
		if err != nil {
			return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "Cannot inspect native DPU uplink", Fields: []diagnostic.Field{{Label: "interface", Value: name}}, Cause: err}
		}
		if filepath.Base(driver) != "mlx5_core" {
			return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "DPU uplink must use the native mlx5 driver", Fields: []diagnostic.Field{{Label: "interface", Value: name}, {Label: "actual driver", Value: filepath.Base(driver)}}, Cause: fmt.Errorf("expected mlx5_core")}
		}
	}
	return nil
}
