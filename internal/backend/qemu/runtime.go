// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT
package qemu

import (
	"context"
	toolqemu "github.com/NVIDIA/vmctl/internal/clients/qemu"
	"github.com/NVIDIA/vmctl/internal/diagnostic"
	"github.com/NVIDIA/vmctl/internal/domain"
	"github.com/NVIDIA/vmctl/internal/nativeqemu"
	"path/filepath"
)

func (b *Backend) selectRuntime(ctx context.Context, saved *domain.QEMURuntime) (*domain.QEMURuntime, error) {
	if b.resolveRuntime != nil {
		return b.resolveRuntime(ctx, saved)
	}
	directory, expected := b.Config.QEMURuntimePath, b.Config.QEMURuntimeBuildID
	if saved != nil {
		directory, expected = saved.Directory, saved.BuildID
	}
	if directory == "" {
		directory = filepath.Join(nativeqemu.Root, "current")
	}
	m, err := nativeqemu.ValidateDirectory(ctx, directory, expected)
	if err != nil {
		return nil, err
	}
	if saved != nil && saved.Version != m.Version {
		return nil, &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "prepared QEMU runtime version changed", Fields: []diagnostic.Field{{Label: "build ID", Value: saved.BuildID}, {Label: "expected version", Value: saved.Version}, {Label: "actual version", Value: m.Version}}}
	}
	directory, err = filepath.EvalSymlinks(directory)
	if err != nil {
		return nil, err
	}
	identity := &domain.QEMURuntime{Directory: directory, BuildID: m.BuildID, Version: m.Version}
	if saved != nil {
		identity.MachineType = saved.MachineType
	}
	return identity, nil
}

// PinMachine resolves aliases once, while creating the machine. A later runtime
// upgrade must not silently change the virtual hardware presented to the guest.
func (b *Backend) PinMachine(ctx context.Context, machine domain.Machine) (domain.Machine, error) {
	client, ok := b.tool().(*toolqemu.Live)
	if !ok {
		return machine, nil
	}
	selected, err := b.selectRuntime(ctx, nil)
	if err != nil {
		return machine, err
	}
	machine.MachineType, err = client.ResolveMachineType(ctx, machine.Arch, machine.MachineType, selected.Directory)
	return machine, err
}

func (b *Backend) SelectRestoreRuntime(ctx context.Context, machine domain.Machine, version, buildID string, legacy bool) (domain.Machine, error) {
	var selected *domain.QEMURuntime
	var err error
	if legacy && buildID == "" && len(machine.Devices) == 0 {
		selected, err = b.selectRuntime(ctx, nil)
	} else {
		if b.Config.QEMURuntimePath != "" && (buildID == "" || buildID == b.Config.QEMURuntimeBuildID) {
			configured, err := b.selectRuntime(ctx, nil)
			if err != nil {
				return machine, err
			}
			if configured.Version == version {
				machine.QEMU = configured
				return machine, nil
			}
		}
		var path string
		var m nativeqemu.Manifest
		path, m, err = nativeqemu.Find(ctx, "", buildID, version)
		selected = &domain.QEMURuntime{Directory: path, BuildID: m.BuildID, Version: m.Version}
	}
	if err != nil {
		return machine, err
	}
	machine.QEMU = selected
	return machine, nil
}
