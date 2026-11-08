// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT
package stack

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/NVIDIA/vmctl/internal/domain"
	"github.com/NVIDIA/vmctl/internal/lifecycle"
	"github.com/NVIDIA/vmctl/internal/pciplan"
	"github.com/NVIDIA/vmctl/internal/state"
)

func (r *recordingRuntime) UpdateMachineHardware(ctx context.Context, target, stack string, expected, desired lifecycle.StackMachineHardware) (domain.Machine, error) {
	r.events = append(r.events, "update-hardware:"+target)
	if r.store != nil {
		return lifecycle.NewMachineService(r.store, nil, nil, nil).UpdateStackHardware(ctx, target, stack, expected, desired)
	}
	return domain.Machine{ID: target, State: domain.MachineStopped, Devices: desired.Devices, Volumes: desired.Volumes, NICs: desired.NICs}, nil
}
func TestStackHardwareRemovalRestartsWithoutRecreatingMachine(t *testing.T) {
	store := state.MustNew(t.TempDir())
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	volume := domain.Volume{ID: "data-id", Name: "demo/data", Stack: "demo", Type: domain.VolumeTypeData, Phase: domain.VolumeReady, SizeBytes: 4096, Path: filepath.Join(store.Dir(), "data.raw")}
	if err := store.AddVolume(t.Context(), volume); err != nil {
		t.Fatal(err)
	}
	layout, err := pciplan.Plan("node", []pciplan.Device{{ID: "root-disk"}, {ID: "volume:data-id"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	machine := matchingStackMachine(domain.MachineRunning, nil)
	machine.Hardware = layout
	machine.Runtime = &domain.Runtime{Generation: "old", Phase: domain.RuntimeRunning, BootID: "old"}
	machine.Volumes = []domain.VolumeAttachment{{VolumeID: volume.ID, Type: volume.Type, Path: volume.Path}}
	if err := store.Add(t.Context(), machine); err != nil {
		t.Fatal(err)
	}
	runtime := &recordingRuntime{store: store}
	service := NewStackService(store, runtime)
	config := Config{Version: FormatVersionV6, Name: "demo", VMs: map[string]VMConfig{"node": {Image: "base", NICs: []NICConfig{}}}}
	targets, err := service.ResolveUp(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	resolved := matchingResolvedStackMachine(machine, nil)
	request := UpRequest{Config: config, Machines: map[string]ResolvedMachine{"node": resolved}}
	_, err = service.Up(t.Context(), config, targets, request)
	var restart *GuestRestartRequiredError
	if !errors.As(err, &restart) || len(runtime.events) != 0 {
		t.Fatalf("restart authorization = %v, effects=%v", err, runtime.events)
	}
	request.RestartAuthorized = true
	request.ForceRestart = true
	if _, err := service.Up(t.Context(), config, targets, request); err != nil {
		t.Fatal(err)
	}
	want := []string{"kill:" + machine.ID, "update-hardware:" + machine.ID, "start:" + machine.ID, "inspect-exports:demo"}
	if !reflect.DeepEqual(runtime.events, want) {
		t.Fatalf("events=%v, want %v", runtime.events, want)
	}
	saved, err := store.Resolve(t.Context(), machine.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(saved.Volumes) != 0 || !reflect.DeepEqual(saved.Hardware, layout) {
		t.Fatal("removal did not preserve the machine's PCI map")
	}
}
