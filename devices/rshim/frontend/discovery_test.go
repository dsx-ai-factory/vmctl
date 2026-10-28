// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package frontend

import (
	"testing"

	"github.com/nvidia-dev/vmctl/devices/rshim/model"
)

// Literal offsets exercise the published extension independently of its Go
// register constants. Discovery never touches guest memory or consumes data.
func TestOptionalDMADiscoveryRegistersDoNotFaultStockInterface(t *testing.T) {
	b := model.New("discovery/host")
	f := New(b)
	if got := f.Read(0x700010, 8); got != b.Session() {
		t.Fatalf("DMA session register=%d want=%d", got, b.Session())
	}
	if got := f.Read(0x700038, 8); got != 1<<20 {
		t.Fatalf("DMA maximum chunk=%d want=%d", got, 1<<20)
	}
	if f.Read(model.FabricDimension, 8) != 1 || f.Read(model.BootFIFOCount, 8) != 0 {
		t.Fatal("DMA discovery changed the legacy interface")
	}
	if err := f.Events(); err != nil {
		t.Fatal(err)
	}
}
