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
)

// DefaultBuildID identifies the recipe shipped by this vm revision, without
// contacting a repository or executing any installed build.
func DefaultBuildID() string { return native.BuildID() }

func DefaultInstalled() (bool, error) {
	root, err := UserRoot()
	if err != nil {
		return false, err
	}
	for _, base := range []string{root, Root} {
		path := filepath.Join(base, DefaultBuildID())
		if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			return false, registryError(path, err)
		}
		return true, nil
	}
	return false, nil
}

type Build struct {
	ID        string `json:"build_id"`
	Version   string `json:"qemu_version,omitempty"`
	Directory string `json:"directory,omitempty"`
	Installed bool   `json:"installed"`
	Default   bool   `json:"default"`
	Active    bool   `json:"active"`
	Project   bool   `json:"project"`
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
	paths := map[string]string{defaultID: ""}
	for _, id := range []string{active, projectID} {
		if id != "" {
			paths[id] = ""
		}
	}
	for _, root := range []string{hostRoot, userRoot} {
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
			// Host directories from before runtime manifests were introduced
			// cannot be selected by ID.
			if _, err := os.Lstat(filepath.Join(dir, ManifestName)); errors.Is(err, os.ErrNotExist) && root == hostRoot {
				continue
			} else if err != nil {
				return nil, registryError(dir, err)
			}
			paths[id] = dir
		}
	}
	if configuredPath != "" {
		paths[configuredID] = configuredPath
	}
	rows := make([]Build, 0, len(paths))
	for _, id := range slices.Sorted(maps.Keys(paths)) {
		dir := paths[id]
		row := Build{ID: id, Directory: dir, Installed: dir != "", Default: id == defaultID, Active: id == active, Project: id == projectID}
		if dir != "" {
			manifest, err := readManifest(dir, id)
			if err != nil {
				return nil, err
			}
			row.Version = manifest.Version
		} else if row.Default {
			row.Version = native.QEMUVersion
		}
		rows = append(rows, row)
	}
	return rows, nil
}

func registryError(path string, cause error) error {
	return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "VMM registry cannot be inspected",
		Fields: []diagnostic.Field{{Label: "expected path", Value: path}}, Cause: cause}
}
