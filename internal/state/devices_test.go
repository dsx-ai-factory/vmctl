// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package state

import (
	"testing"

	"github.com/nvidia-dev/vmctl/internal/domain"
)

func TestNativeBindingCannotBeClonedIntoAnotherMachine(t *testing.T) {
	store := &Store{}
	machine := domain.Machine{Name: "host0", State: domain.MachineStopped, Devices: []domain.DeviceAttachment{{Name: "simple", DeviceID: "device-id", Port: "left"}}}
	err := store.ValidateMachineClone(machine)
	want := "machine with native device bindings cannot be cloned\n  machine: host0\n  hint: declare a new device and machine in a stack instead"
	if err == nil || err.Error() != want {
		t.Fatalf("error=%v; want %s", err, want)
	}
}
