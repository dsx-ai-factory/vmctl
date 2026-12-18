// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package nativeqemu

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"

	"github.com/NVIDIA/vmctl/internal/diagnostic"
	"github.com/NVIDIA/vmctl/internal/vmm"
)

// ResolvePin finds an exact build without following the mutable current alias.
// A matching, explicitly configured runtime takes precedence over registrations.
func ResolvePin(ctx context.Context, id, configuredPath, configuredID string) (string, Manifest, error) {
	if err := vmm.ValidateBuildID(id); err != nil {
		return "", Manifest{}, err
	}
	if configuredPath != "" && id == configuredID {
		return verifyPin(ctx, id, configuredPath)
	}
	root, err := UserRoot()
	if err != nil {
		return "", Manifest{}, err
	}
	return lookupPin(ctx, id, root, Root)
}

// UserRoot is shared across state directories, but not host architectures.
// A single recipe ID can have distinct binaries on a shared home directory.
func UserRoot() (string, error) {
	data := os.Getenv("XDG_DATA_HOME")
	if !filepath.IsAbs(data) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "VMM installation directory cannot be determined", Cause: err}
		}
		data = filepath.Join(home, ".local", "share")
	}
	return filepath.Join(data, "vm", "vmm", runtime.GOARCH), nil
}

func registeredPath(root, id string) (string, error) {
	path := filepath.Join(root, id)
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		return "", nil
	} else if err != nil {
		return "", &diagnostic.Error{
			Code: diagnostic.CodeUnavailable, Summary: "pinned VMM build cannot be inspected",
			Fields: []diagnostic.Field{{Label: "build ID", Value: id}, {Label: "runtime directory", Value: path}}, Cause: err,
		}
	}
	return path, nil
}

// Earlier user installs shared one flat registry. Keep compatible builds in
// place, but never let another architecture's copy occupy this host's slot.
func userBuildPath(root, id string) (string, error) {
	if path, err := registeredPath(root, id); err != nil || path != "" {
		return path, err
	}
	legacy := filepath.Join(filepath.Dir(root), id)
	m, err := readManifestFile(legacy)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if m.foreignBuild(id) {
		return "", nil
	}
	return legacy, nil
}

func (m Manifest) foreignBuild(id string) bool {
	return m.BuildID == id && m.Version != "" && m.HostArchitecture != "" && m.HostArchitecture != runtime.GOARCH
}

func registeredBuild(userRoot, hostRoot, id string) (string, error) {
	if path, err := userBuildPath(userRoot, id); err != nil || path != "" {
		return path, err
	}
	return registeredPath(hostRoot, id)
}

func lookupPin(ctx context.Context, id, userRoot, hostRoot string) (string, Manifest, error) {
	path, err := registeredBuild(userRoot, hostRoot, id)
	if err != nil {
		return "", Manifest{}, err
	}
	if path != "" {
		// A damaged registration is an error even if another copy exists.
		return verifyPin(ctx, id, path)
	}
	return "", Manifest{}, &diagnostic.Error{
		Code: diagnostic.CodeNotFound, Summary: "pinned VMM build is not installed",
		Fields: []diagnostic.Field{
			{Label: "required build ID", Value: id},
			{Label: "expected user directory", Value: filepath.Join(userRoot, id)},
			{Label: "expected host directory", Value: filepath.Join(hostRoot, id)},
		},
		Hint: "install the matching QEMU build for this host or update the VMM pin",
	}
}

func verifyPin(ctx context.Context, id, path string) (string, Manifest, error) {
	directory, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", Manifest{}, &diagnostic.Error{
			Code: diagnostic.CodeUnavailable, Summary: "pinned VMM directory cannot be resolved",
			Fields: []diagnostic.Field{{Label: "build ID", Value: id}, {Label: "runtime directory", Value: path}}, Cause: err,
		}
	}
	manifest, err := ValidateDirectory(ctx, directory, id)
	if err != nil {
		return "", Manifest{}, err
	}
	return directory, manifest, nil
}
