// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package qemu

import (
	"testing"

	"github.com/NVIDIA/vmctl/internal/backend"
	"github.com/NVIDIA/vmctl/internal/domain"
)

func TestStartRequestCarriesIPMI(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		machine := domain.Machine{ID: "id", Name: "host", Arch: "aarch64", DiskPath: "/state/machines/id/disk.qcow2", IPMI: enabled}
		if got := startRequest(machine, domain.NetworkAttachment{}, backend.StartOptions{}); got.IPMI != enabled {
			t.Fatalf("IPMI = %t, want %t", got.IPMI, enabled)
		}
	}
}
