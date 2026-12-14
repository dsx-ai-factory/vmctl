// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package app

import (
	"context"

	"github.com/NVIDIA/vmctl/internal/domain"
	"github.com/NVIDIA/vmctl/internal/nativeqemu"
	vmstack "github.com/NVIDIA/vmctl/internal/stack"
	"github.com/NVIDIA/vmctl/internal/vmdconfig"
)

// A chip-only binding controls power without adding a native device to QEMU.
func stackUsesNativeDevice(vm vmstack.VMConfig, devices map[string]domain.VirtualDevice) bool {
	for _, binding := range vm.Devices {
		if !devices[binding.Source].Descriptor.Ports[binding.Port].Chip {
			return true
		}
	}
	return false
}

// Resolve the same VMM selection during stack preflight and
// direct, BMC and recovery starts. A changed pin must not replace a previously
// prepared launch or the exact runtime selected for a checkpoint restore.
func applyLaunchPin(ctx context.Context, machine *domain.Machine, stateDir string, config vmdconfig.VMDConfig) error {
	if machine.Runtime != nil || (machine.BootIntent != nil && machine.BootIntent.RestoreExecution != "") {
		return nil
	}
	native := false
	for _, binding := range machine.Devices {
		if !binding.Descriptor.Ports[binding.Port].Chip {
			native = true
			break
		}
	}
	selected, err := selectVMMRuntime(ctx, stateDir, config, machine.StackVMMBuildID, native, machine.QEMU)
	if err != nil {
		return err
	}
	machine.QEMU = selected
	return nil
}

func selectVMMRuntime(ctx context.Context, stateDir string, config vmdconfig.VMDConfig, stackID string, native bool, saved *domain.QEMURuntime) (*domain.QEMURuntime, error) {
	if native {
		id, err := launchVMMBuildID(stateDir, config, stackID)
		if err != nil {
			return nil, err
		}
		if id != "" {
			path, manifest, err := nativeqemu.ResolvePin(ctx, id, config.QEMURuntimePath, config.QEMURuntimeBuildID)
			if err != nil {
				return nil, err
			}
			return &domain.QEMURuntime{Directory: path, BuildID: manifest.BuildID, Version: manifest.Version, VMMPinned: true}, nil
		}
		// The backend is shared by projects. Resolve a request-specific
		// directory here on first use or when clearing a managed selection.
		if config.QEMURuntimePath != "" && (saved == nil || saved.VMMPinned) {
			manifest, err := nativeqemu.ValidateDirectory(ctx, config.QEMURuntimePath, config.QEMURuntimeBuildID)
			if err != nil {
				return nil, err
			}
			return &domain.QEMURuntime{Directory: config.QEMURuntimePath, BuildID: manifest.BuildID, Version: manifest.Version, VMMPinned: true}, nil
		}
	}
	if saved != nil && saved.VMMPinned {
		// A cleared selection must not keep the last VMM-managed build alive.
		return nil, nil
	}
	return saved, nil
}

func launchVMMBuildID(stateDir string, config vmdconfig.VMDConfig, stackID string) (string, error) {
	if stackID != "" {
		return stackID, nil
	}
	if config.VMMBuildID != "" {
		return config.VMMBuildID, nil
	}
	if stateDir != "" {
		active, err := nativeqemu.ActiveBuildID(stateDir)
		if err != nil || active != "" {
			return active, err
		}
	}
	// An explicit runtime directory takes precedence over the bundled recipe.
	if config.QEMURuntimePath != "" {
		return "", nil
	}
	installed, err := nativeqemu.DefaultInstalled()
	if err != nil || !installed {
		return "", err
	}
	return nativeqemu.DefaultBuildID(), nil
}
