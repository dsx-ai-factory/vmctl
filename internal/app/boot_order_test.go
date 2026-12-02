// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package app

import (
	"testing"
	"time"

	"github.com/NVIDIA/vmctl/internal/domain"
	"github.com/NVIDIA/vmctl/internal/machinespec"
)

func TestMachineRegistrationOwnsDefaultBootOrder(t *testing.T) {
	spec := machinespec.ResolvedMachineSpec{BoardType: domain.BlueFieldBMCBoard, MemoryMergeDisabled: true, BootOrder: []string{domain.BootNetwork, domain.BootDisk}}
	machine := machineFromResolvedSpec(spec, time.Time{})
	spec.BootOrder[0] = domain.BootDisk
	if machine.BootOrder[0] != domain.BootNetwork || machine.BootSetting != nil || machine.BoardType != domain.BlueFieldBMCBoard || !machine.MemoryMergeDisabled {
		t.Fatalf("registration=%+v", machine)
	}
}
