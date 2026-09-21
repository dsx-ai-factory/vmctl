// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package stack

import (
	"context"
	"fmt"
	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/internal/state"
	"testing"
)

type controllerFenceRuntime struct{ recordingRuntime }

func (r *controllerFenceRuntime) StopMachine(ctx context.Context, id string) (domain.Machine, error) {
	devices, err := r.store.ListDevices(ctx)
	if err != nil {
		return domain.Machine{}, err
	}
	for _, d := range devices {
		if d.ControllerEpoch != "" {
			return domain.Machine{}, fmt.Errorf("controller still has authority when stopping %s", id)
		}
	}
	return r.recordingRuntime.StopMachine(ctx, id)
}
func TestStackStopRevokesControllersBeforeStoppingMachines(t *testing.T) {
	store := state.MustNew(t.TempDir())
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := store.AddDevice(t.Context(), domain.VirtualDevice{ID: "power", Name: "board/power", Stack: "board", Descriptor: domain.DeviceDescriptor{Controller: true}}); err != nil {
		t.Fatal(err)
	}
	if err := store.Add(t.Context(), domain.Machine{ID: "host", Name: "host", Stack: "board", State: domain.MachineRunning}); err != nil {
		t.Fatal(err)
	}
	if err := store.SetStackControllers(t.Context(), "board", true); err != nil {
		t.Fatal(err)
	}
	runtime := &controllerFenceRuntime{recordingRuntime{store: store}}
	s := StackService{Store: store, Runtime: runtime}
	if _, err := s.Stop(t.Context(), Config{Name: "board", VMs: map[string]VMConfig{"host": {}}}, nil); err != nil {
		t.Fatal(err)
	}
}
