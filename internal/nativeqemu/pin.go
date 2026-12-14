// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package nativeqemu

import (
	"context"
	"errors"
	"os"
	"path/filepath"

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

// UserRoot is shared across the state directories of one user.
func UserRoot() (string, error) {
	data := os.Getenv("XDG_DATA_HOME")
	if !filepath.IsAbs(data) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "VMM installation directory cannot be determined", Cause: err}
		}
		data = filepath.Join(home, ".local", "share")
	}
	return filepath.Join(data, "vm", "vmm"), nil
}

func lookupPin(ctx context.Context, id, userRoot, hostRoot string) (string, Manifest, error) {
	userPath := filepath.Join(userRoot, id)
	hostPath := filepath.Join(hostRoot, id)
	for _, path := range []string{userPath, hostPath} {
		if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			return "", Manifest{}, &diagnostic.Error{
				Code: diagnostic.CodeUnavailable, Summary: "pinned VMM build cannot be inspected",
				Fields: []diagnostic.Field{{Label: "build ID", Value: id}, {Label: "runtime directory", Value: path}}, Cause: err,
			}
		}
		// A damaged registration is an error even if another copy exists.
		return verifyPin(ctx, id, path)
	}
	return "", Manifest{}, &diagnostic.Error{
		Code: diagnostic.CodeNotFound, Summary: "pinned VMM build is not installed",
		Fields: []diagnostic.Field{
			{Label: "required build ID", Value: id},
			{Label: "expected user directory", Value: userPath},
			{Label: "expected host directory", Value: hostPath},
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
