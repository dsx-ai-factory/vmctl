// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package app

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	qemubackend "github.com/NVIDIA/vmctl/internal/backend/qemu"
	toolqemu "github.com/NVIDIA/vmctl/internal/clients/qemu"
	"github.com/NVIDIA/vmctl/internal/diagnostic"
	"github.com/NVIDIA/vmctl/internal/domain"
	"github.com/NVIDIA/vmctl/internal/stackbundle"
	"github.com/NVIDIA/vmctl/internal/vmdconfig"
)

// Stop at the version probe, after real bundle and platform validation but
// before any restore resources are created.
type restoreVersionProbe struct {
	toolqemu.Client
	selected *domain.QEMURuntime
	stop     error
}

func (p *restoreVersionProbe) LaunchVersion(_ context.Context, request toolqemu.StartRequest) (string, error) {
	p.selected = request.QEMU
	return "", p.stop
}

func TestVMMRestoreUsesRequestRuntimeBeforeRegistries(t *testing.T) {
	root, directory := t.TempDir(), t.TempDir()
	t.Setenv("XDG_DATA_HOME", root)
	captured := domain.QEMURuntime{Directory: "/source/runtime", BuildID: strings.Repeat("ab", 32),
		Version: "11.1.0", MachineType: "virt-11.1", VMMPinned: true}
	project := vmdconfig.Default()
	project.QEMURuntimePath, project.QEMURuntimeBuildID = directory, captured.BuildID
	project.VMMBuildID = strings.Repeat("c", 64)
	writeTestVMM(t, directory, captured.BuildID, captured.Version)
	bundle := restorePreflightBundle(t, captured, strings.Repeat("b", 64))
	probe := &restoreVersionProbe{stop: errors.New("version probe reached")}
	shared := qemubackend.NewWithClient(probe)
	factory := NewRuntimeFactory(RuntimeDependencies{Backend: shared})
	restore := func(config vmdconfig.VMDConfig) error {
		t.Helper()
		probe.selected = nil
		app, err := factory(t.Context(), Scope{DaemonRequest: true, StateDir: t.TempDir(), VMDConfig: config})
		if err != nil {
			t.Fatal(err)
		}
		err = app.Stacks.Restore(t.Context(), bundle)
		if closeErr := app.Close(); closeErr != nil {
			t.Fatal(closeErr)
		}
		return err
	}

	want := captured
	want.Directory = directory
	if err := restore(project); !errors.Is(err, probe.stop) || probe.selected == nil || *probe.selected != want {
		t.Fatalf("restore with only a project runtime selected %+v, want %+v: %v", probe.selected, want, err)
	}
	if shared.Config.QEMURuntimePath != "" || shared.Config.QEMURuntimeBuildID != "" {
		t.Fatal("restore modified the shared backend")
	}
	if err := restore(vmdconfig.Default()); !diagnostic.IsCode(err, diagnostic.CodeNotFound) || probe.selected != nil {
		t.Fatalf("another project inherited the previous runtime: %+v, %v", probe.selected, err)
	}
	other := project
	other.QEMURuntimeBuildID = project.VMMBuildID
	other.QEMURuntimePath = t.TempDir()
	writeTestVMM(t, other.QEMURuntimePath, other.QEMURuntimeBuildID, captured.Version)
	if err := restore(other); !diagnostic.IsCode(err, diagnostic.CodeNotFound) || probe.selected != nil {
		t.Fatalf("restore substituted the project pin for the captured build: %+v, %v", probe.selected, err)
	}
	writeTestVMM(t, directory, captured.BuildID, "11.0.0")
	if err := restore(project); !diagnostic.IsCode(err, diagnostic.CodeNotFound) || probe.selected != nil {
		t.Fatalf("restore accepted a different QEMU version: %+v, %v", probe.selected, err)
	}
	writeTestVMM(t, directory, captured.BuildID, captured.Version)
	installTestVMM(t, root, captured.BuildID, captured.Version)
	if err := restore(project); !errors.Is(err, probe.stop) || probe.selected == nil || *probe.selected != want {
		t.Fatalf("registry displaced the matching project path: %+v, %v", probe.selected, err)
	}
}

func restorePreflightBundle(t *testing.T, captured domain.QEMURuntime, stackPin string) string {
	t.Helper()
	dir := t.TempDir()
	spec := domain.Machine{ID: "node", Name: "node", Stack: "lab", Arch: "aarch64", MachineType: captured.MachineType,
		DiskPath: "/source/disk", Runtime: &domain.Runtime{QEMU: &captured}}
	if err := os.MkdirAll(filepath.Join(dir, spec.Stack, spec.Name), 0700); err != nil {
		t.Fatal(err)
	}
	files := make(map[string]stackbundle.File)
	for _, name := range []string{"disk.qcow2", "execution.bin"} {
		path := filepath.Join(spec.Stack, spec.Name, name)
		data := []byte(name)
		if err := os.WriteFile(filepath.Join(dir, path), data, 0600); err != nil {
			t.Fatal(err)
		}
		files[name] = stackbundle.File{Path: path, Size: int64(len(data)), SHA256: fmt.Sprintf("%x", sha256.Sum256(data))}
	}
	manifest, err := json.Marshal(stackbundle.Bundle{Version: stackbundle.Version,
		Stack:    domain.StackRegistration{Name: spec.Stack, VMMBuildID: stackPin},
		Machines: map[string]stackbundle.Machine{spec.Name: {Spec: spec, QEMUVersion: captured.Version, QEMUBuildID: captured.BuildID, Files: files}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bundle.json"), manifest, 0600); err != nil {
		t.Fatal(err)
	}
	return dir
}
