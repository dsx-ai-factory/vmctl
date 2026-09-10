// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"testing"

	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/internal/state"
)

func TestDetachConfigDrive(t *testing.T) {
	for _, status := range []domain.MachineState{domain.MachineStopped, domain.MachineRunning} {
		t.Run(string(status), func(t *testing.T) {
			store := state.MustNew(t.TempDir())
			machine := domain.Machine{ID: "test-host", Name: "host", State: status, ConfigDrivePath: "/config.img", DiskPath: "/root.qcow2"}
			if err := store.Add(t.Context(), machine); err != nil {
				t.Fatal(err)
			}
			service := NewMachineService(store, nil, nil, nil)
			_, err := service.DetachConfigDrive(t.Context(), machine.ID)
			if (err != nil) != (status != domain.MachineStopped) {
				t.Fatalf("detach: %v", err)
			}
			got, err := store.Resolve(t.Context(), machine.ID)
			if err != nil {
				t.Fatal(err)
			}
			if got.DiskPath != machine.DiskPath {
				t.Fatal("root disk changed")
			}
			if (got.ConfigDrivePath == "") != (status == domain.MachineStopped) {
				t.Fatalf("config path: %q", got.ConfigDrivePath)
			}
		})
	}
}
