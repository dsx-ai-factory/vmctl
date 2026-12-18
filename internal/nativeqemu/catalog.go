// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package nativeqemu

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/NVIDIA/vmctl/internal/clients/qemu/native"
	"github.com/NVIDIA/vmctl/internal/diagnostic"
	"golang.org/x/sys/unix"
)

// DefaultBuildID identifies the recipe shipped by this vm revision, without
// contacting a repository or executing any installed build.
func DefaultBuildID() string { return native.BuildID() }

func DefaultInstalled() (bool, error) {
	root, err := UserRoot()
	if err != nil {
		return false, err
	}
	return defaultInstalled(root, Root)
}

func defaultInstalled(userRoot, hostRoot string) (bool, error) {
	path, err := registeredBuild(userRoot, hostRoot, DefaultBuildID())
	if err != nil || path == "" {
		return false, err
	}
	// Explicit pins must report a dangling registration. An implicit
	// default, however, must leave the prior runtime selection available.
	if err := checkRegistrationTarget(path); errors.Is(err, os.ErrNotExist) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	return true, nil
}

func checkRegistrationTarget(path string) error {
	if _, err := os.Stat(path); err != nil {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "QEMU runtime registration target is unavailable",
			Fields: []diagnostic.Field{{Label: "runtime registration", Value: path}}, Cause: err}
	}
	return nil
}

type Build struct {
	ID        string `json:"build_id"`
	Version   string `json:"qemu_version,omitempty"`
	Directory string `json:"directory,omitempty"`
	Installed bool   `json:"installed"`
	Default   bool   `json:"default"`
	Active    bool   `json:"active"`
	Project   bool   `json:"project"`
	// Keep the diagnostic intact until the CLI renders this row.
	Problem error `json:"-"`
}

// ListBuilds reads registration metadata only. Selection always verifies the
// inventory and architecture again before a runtime can be used.
func ListBuilds(stateDir, projectID, configuredPath, configuredID string) ([]Build, error) {
	root, err := UserRoot()
	if err != nil {
		return nil, err
	}
	active, err := ActiveBuildID(stateDir)
	if err != nil {
		return nil, err
	}
	return listBuilds(root, Root, projectID, active, configuredPath, configuredID)
}

func listBuilds(userRoot, hostRoot, projectID, active, configuredPath, configuredID string) ([]Build, error) {
	defaultID := DefaultBuildID()
	builds := map[string]Build{defaultID: {}}
	for _, id := range []string{active, projectID} {
		if id != "" {
			builds[id] = Build{}
		}
	}
	legacy := filepath.Dir(userRoot)
	for _, root := range []string{hostRoot, legacy, userRoot} {
		entries, err := os.ReadDir(root)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, registryError(root, err)
		}
		for _, entry := range entries {
			id := entry.Name()
			if !validDigest(id) || id != strings.ToLower(id) {
				continue
			}
			dir := filepath.Join(root, id)
			if entry.Type()&os.ModeSymlink != 0 {
				if targetErr := checkRegistrationTarget(dir); targetErr != nil {
					if registryIOFailure(targetErr) {
						return nil, targetErr
					}
					// A missing flat registration falls through to the host.
					if root != legacy || builds[id].Directory == "" || !errors.Is(targetErr, os.ErrNotExist) {
						builds[id] = Build{Directory: dir, Problem: targetErr}
					}
					continue
				}
			}
			manifest, err := readManifestFile(dir)
			// Ignore pre-manifest builds unless the architecture-specific
			// user directory blocks a lower-priority copy. Pin lookup selects
			// that directory before validation and cannot use the other copy.
			if errors.Is(err, os.ErrNotExist) && (root != userRoot || builds[id].Directory == "") {
				continue
			}
			if registryIOFailure(err) {
				return nil, err
			}
			if err == nil {
				// A flat registration for a different host must not obscure
				// the host build that pin selection would use.
				if root == legacy && manifest.foreignBuild(id) && builds[id].Directory != "" {
					continue
				}
				err = manifest.validateIdentity(dir, id)
			}
			builds[id] = catalogBuild(dir, manifest, err)
		}
	}
	if configuredPath != "" {
		manifest, err := readManifest(configuredPath, configuredID)
		if registryIOFailure(err) {
			return nil, err
		}
		builds[configuredID] = catalogBuild(configuredPath, manifest, err)
	}
	rows := make([]Build, 0, len(builds))
	for _, id := range slices.Sorted(maps.Keys(builds)) {
		row := builds[id]
		row.ID, row.Default, row.Active, row.Project = id, id == defaultID, id == active, id == projectID
		if row.Directory == "" && row.Default {
			row.Version = native.QEMUVersion
		}
		rows = append(rows, row)
	}
	return rows, nil
}

// Unreadable registrations and malformed links belong to the affected row.
// Propagate storage failures instead of presenting an incomplete catalog.
func registryIOFailure(err error) bool {
	var pathErr *os.PathError
	return errors.As(err, &pathErr) && !errors.Is(err, os.ErrNotExist) &&
		!errors.Is(err, os.ErrPermission) && !errors.Is(err, unix.ENOTDIR) && !errors.Is(err, unix.ELOOP)
}

func catalogBuild(directory string, m Manifest, problem error) Build {
	if problem != nil {
		return Build{Directory: directory, Problem: problem}
	}
	return Build{Directory: directory, Version: m.Version, Installed: true}
}

func registryError(path string, cause error) error {
	return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "VMM registry cannot be inspected",
		Fields: []diagnostic.Field{{Label: "expected path", Value: path}}, Cause: cause}
}
