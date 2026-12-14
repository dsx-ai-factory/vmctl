// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NVIDIA/vmctl/internal/diagnostic"
	"github.com/NVIDIA/vmctl/internal/domain"
	"github.com/NVIDIA/vmctl/internal/nativeqemu"
	vmstack "github.com/NVIDIA/vmctl/internal/stack"
	"github.com/NVIDIA/vmctl/internal/vmdconfig"
	"github.com/NVIDIA/vmctl/pkg/device"
)

func installTestVMM(t *testing.T, root, id, version string) {
	t.Helper()
	path := filepath.Join(root, "vm", "vmm", id)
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
	config.QEMURuntimePath = filepath.Join(configured, "vm", "vmm", config.QEMURuntimeBuildID)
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
