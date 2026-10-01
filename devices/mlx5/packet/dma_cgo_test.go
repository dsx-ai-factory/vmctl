// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
//go:build cgo

package packet

import (
	"github.com/nvidia-dev/vmctl/internal/subprocess"
	"testing"
)

func TestDMABuffersCrossCgoBoundary(t *testing.T) {
	if err := subprocess.Run(t.Context(), subprocess.Spec{Operation: "exercise packet DMA through cgo", Executable: "go", Arguments: []string{"run", "./testdata/dma-cgo"}, CaptureOutput: true}); err != nil {
		t.Fatal(err)
	}
}
