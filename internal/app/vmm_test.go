// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package app

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/NVIDIA/vmctl/internal/diagnostic"
	"github.com/NVIDIA/vmctl/internal/domain"
	"github.com/NVIDIA/vmctl/internal/nativeqemu"
	vmstack "github.com/NVIDIA/vmctl/internal/stack"
	"github.com/NVIDIA/vmctl/internal/state"
	"github.com/NVIDIA/vmctl/internal/vmdconfig"
	"github.com/NVIDIA/vmctl/pkg/device"
)

func installTestVMM(t *testing.T, root, id, version string) {
	t.Helper()
	writeTestVMM(t, filepath.Join(root, "vm", "vmm", runtime.GOARCH, id), id, version)
}

func writeTestVMM(t *testing.T, path, id, version string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(path, "bin"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, isa := range []string{"x86_64", "aarch64"} {
		if err := os.WriteFile(filepath.Join(path, "bin", "qemu-system-"+isa), []byte("test fixture"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := nativeqemu.WriteManifest(t.Context(), path, id, version); err != nil {
		t.Fatal(err)
	}
}

func TestVMMStackPinChangesOnBMCPowerCycle(t *testing.T) {
	ctx := t.Context()
	root, dir := t.TempDir(), t.TempDir()
	t.Setenv("XDG_DATA_HOME", root)
	initial := nativeqemu.DefaultBuildID()
	first, second := strings.Repeat("a", 64), strings.Repeat("b", 64)
	for _, id := range []string{initial, first, second} {
		installTestVMM(t, root, id, "11.1.0")
	}
	store := state.MustNew(dir)
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	d := domain.VirtualDevice{ID: "device-id", Name: "lab/device", Stack: "lab",
		Descriptor: device.Descriptor{ABI: 2, Name: "device", Ports: map[string]device.PCIInterface{"pci": {}}},
		Ports:      []domain.DevicePort{{Name: "pci", BindingID: "binding"}}}
	if err := store.AddDevice(ctx, d); err != nil {
		t.Fatal(err)
	}
	m := domain.Machine{ID: "machine-id", Name: "lab/host", Arch: "x86_64", Stack: d.Stack, State: domain.MachineStopped,
		Devices: []domain.DeviceAttachment{{Name: "device", DeviceID: d.ID, Source: d.Name, Port: "pci", Descriptor: d.Descriptor}}}
	if err := store.Add(ctx, m); err != nil {
		t.Fatal(err)
	}
	var events []string
	executor := powerExecutor{factory: NewRuntimeFactory(RuntimeDependencies{
		HostArchitecture: "amd64", Backend: versionWarningBackend{events: &events},
	})}
	assertRunning := func(id string) {
		t.Helper()
		current, err := store.Resolve(ctx, m.ID)
		if err != nil {
			t.Fatal(err)
		}
		if current.State != domain.MachineRunning || current.Runtime == nil || current.Runtime.QEMU == nil || current.Runtime.QEMU.BuildID != id {
			t.Fatalf("expected running build %q, got state %s, runtime %+v", id, current.State, current.Runtime)
		}
	}
	if err := executor.Apply(ctx, dir, m.ID, "On", vmdconfig.Default()); err != nil {
		t.Fatal(err)
	}
	prior := initial
	for _, id := range []string{first, second} {
		if err := store.UpsertStackRegistration(ctx, domain.StackRegistration{Name: d.Stack, VMMBuildID: id}); err != nil {
			t.Fatal(err)
		}
		assertRunning(prior)
		if err := executor.Apply(ctx, dir, m.ID, "PowerCycle", vmdconfig.Default()); err != nil {
			t.Fatal(err)
		}
		assertRunning(id)
		prior = id
	}
	if !slices.Equal(events, []string{"start", "kill", "start", "kill", "start"}) {
		t.Fatalf("unexpected backend calls: %v", events)
	}
}

func TestVMMPinPrecedenceAndUnpin(t *testing.T) {
	root := t.TempDir()
	stateDir := t.TempDir()
	t.Setenv("XDG_DATA_HOME", root)
	project, stack := strings.Repeat("a", 64), strings.Repeat("b", 64)
	active := strings.Repeat("d", 64)
	if err := nativeqemu.SetActiveBuildID(stateDir, active); err != nil {
		t.Fatal(err)
	}
	installTestVMM(t, root, project, "11.0.0")
	installTestVMM(t, root, stack, "11.1.0")
	installTestVMM(t, root, active, "10.1.0")
	installTestVMM(t, root, nativeqemu.DefaultBuildID(), "11.2.0")
	config := vmdconfig.VMDConfig{VMMBuildID: project}
	prior := &domain.QEMURuntime{BuildID: "existing", Version: "10.2.4"}
	machine := domain.Machine{StackVMMBuildID: stack, Devices: []domain.DeviceAttachment{{Port: "pci"}}, QEMU: prior}
	if err := applyLaunchPin(t.Context(), &machine, stateDir, config); err != nil {
		t.Fatal(err)
	}
	if machine.QEMU == nil || !machine.QEMU.VMMPinned || machine.QEMU.BuildID != stack || machine.QEMU.Version != "11.1.0" {
		t.Fatalf("stack pin lost: %+v", machine.QEMU)
	}
	machine.StackVMMBuildID = ""
	if err := applyLaunchPin(t.Context(), &machine, stateDir, config); err != nil {
		t.Fatal(err)
	}
	if machine.QEMU == nil || machine.QEMU.BuildID != project || machine.QEMU.Version != "11.0.0" {
		t.Fatalf("project pin lost: %+v", machine.QEMU)
	}
	machine.StackVMMBuildID = strings.Repeat("c", 64)
	if err := applyLaunchPin(t.Context(), &machine, stateDir, config); !diagnostic.IsCode(err, diagnostic.CodeNotFound) || machine.QEMU.BuildID != project {
		t.Fatalf("missing pin silently changed the selection: %+v, %v", machine.QEMU, err)
	}
	machine.StackVMMBuildID = ""
	config.VMMBuildID = ""
	if err := applyLaunchPin(t.Context(), &machine, stateDir, config); err != nil || machine.QEMU == nil || machine.QEMU.BuildID != active || !machine.QEMU.VMMPinned {
		t.Fatalf("state selection lost: %+v, %v", machine.QEMU, err)
	}
	if err := nativeqemu.SetActiveBuildID(stateDir, strings.Repeat("c", 64)); err != nil {
		t.Fatal(err)
	}
	if err := applyLaunchPin(t.Context(), &machine, stateDir, config); !diagnostic.IsCode(err, diagnostic.CodeNotFound) || machine.QEMU.BuildID != active {
		t.Fatalf("missing active build replaced the previous selection: %+v, %v", machine.QEMU, err)
	}
	if err := nativeqemu.SetActiveBuildID(stateDir, ""); err != nil {
		t.Fatal(err)
	}
	if err := applyLaunchPin(t.Context(), &machine, stateDir, config); err != nil || machine.QEMU == nil || machine.QEMU.BuildID != nativeqemu.DefaultBuildID() {
		t.Fatalf("reset did not select the installed default: %+v, %v", machine.QEMU, err)
	}
	// The shared daemon backend has no access to this project's configuration.
	// Clearing a selection must pass the project's runtime to the backend.
	configured := t.TempDir()
	config.QEMURuntimeBuildID = strings.Repeat("e", 64)
	installTestVMM(t, configured, config.QEMURuntimeBuildID, "11.0.1")
	config.QEMURuntimePath = filepath.Join(configured, "vm", "vmm", runtime.GOARCH, config.QEMURuntimeBuildID)
	for _, saved := range []*domain.QEMURuntime{machine.QEMU, nil} {
		machine.QEMU = saved
		if err := applyLaunchPin(t.Context(), &machine, stateDir, config); err != nil ||
			machine.QEMU == nil || machine.QEMU.Directory != config.QEMURuntimePath || machine.QEMU.BuildID != config.QEMURuntimeBuildID {
			t.Fatalf("configured runtime lost after selection %v: %+v, %v", saved, machine.QEMU, err)
		}
	}
	machine.QEMU = prior
	if err := applyLaunchPin(t.Context(), &machine, stateDir, config); err != nil || machine.QEMU != prior {
		t.Fatalf("legacy launch changed: %+v, %v", machine.QEMU, err)
	}
}

func TestVMMPinsOnlyApplyToNewNativeDeviceStarts(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	stateDir := t.TempDir()
	if err := nativeqemu.SetActiveBuildID(stateDir, strings.Repeat("c", 64)); err != nil {
		t.Fatal(err)
	}
	descriptor := domain.DeviceDescriptor{Ports: map[string]device.PCIInterface{"power": {Chip: true}, "pci": {}}}
	devices := map[string]domain.VirtualDevice{"dev": {Descriptor: descriptor}}
	prior := &domain.QEMURuntime{BuildID: "unchanged"}
	for _, tc := range []struct {
		name, port string
		runtime    *domain.Runtime
		intent     *domain.BootIntent
	}{
		{"ordinary", "", nil, nil},
		{"power only", "power", nil, nil},
		{"prepared", "pci", &domain.Runtime{Phase: domain.RuntimePrepared, QEMU: prior}, nil},
		{"running", "pci", &domain.Runtime{Phase: domain.RuntimeRunning, QEMU: prior}, nil},
		{"checkpoint", "pci", nil, &domain.BootIntent{RestoreExecution: "/checkpoint"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			machine := domain.Machine{Runtime: tc.runtime, BootIntent: tc.intent, QEMU: prior}
			vm := vmstack.VMConfig{}
			if tc.port != "" {
				machine.Devices = []domain.DeviceAttachment{{Descriptor: descriptor, Port: tc.port}}
				vm.Devices = map[string]vmstack.VMDeviceConfig{"link": {Source: "dev", Port: tc.port}}
			}
			if stackUsesNativeDevice(vm, devices) != (tc.port == "pci") {
				t.Fatal("stack preflight misclassified native attachments")
			}
			for _, config := range []vmdconfig.VMDConfig{{}, {VMMBuildID: strings.Repeat("d", 64)}} {
				if err := applyLaunchPin(t.Context(), &machine, stateDir, config); err != nil || machine.QEMU != prior {
					t.Fatalf("unexpected selection: %+v, %v", machine.QEMU, err)
				}
			}
		})
	}
}
