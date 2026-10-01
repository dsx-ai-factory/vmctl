// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
)

var nativeSFID = regexp.MustCompile(`^mlx5_core\.sf\.(0|[1-9][0-9]*)$`)
var nativePCIName = regexp.MustCompile(`^[0-9a-f]{4}:[0-9a-f]{2}:[0-9a-f]{2}\.[0-7]$`)
var nativeSFPort = regexp.MustCompile(`^pf[0-9]+sf([0-9]+)$`)

// Native SFs use software ports and stale-bridge reconciliation, without
// synthetic veth lifetime pins. The auxiliary index is NOT the SF number. Resolve sfnum and
// match a representor on the same PCI function, even after the SF endpoint
// moves into the pod network namespace.
func nativeSFDevice(root, id string) (bool, error) {
	if !nativeSFID.MatchString(id) {
		return false, nil
	}
	device, err := filepath.EvalSymlinks(filepath.Join(root, "bus/auxiliary/devices", id))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, failure(diagnostic.CodeUnavailable, "Cannot resolve native SF device", err)
	}
	parent := filepath.Dir(device)
	if !nativePCIName.MatchString(filepath.Base(parent)) {
		return false, nil
	}
	for path, expected := range map[string]string{device: "mlx5_core.sf", parent: "mlx5_core"} {
		driver, err := os.Readlink(filepath.Join(path, "driver"))
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		if err != nil {
			return false, failure(diagnostic.CodeUnavailable, "Cannot inspect native SF driver", err)
		}
		if filepath.Base(driver) != expected {
			return false, nil
		}
	}
	data, err := os.ReadFile(filepath.Join(device, "sfnum"))
	if err != nil {
		return false, failure(diagnostic.CodeUnavailable, "Cannot read native SF number", err)
	}
	number := strings.TrimSpace(string(data))
	entries, err := os.ReadDir(filepath.Join(root, "class/net"))
	if err != nil {
		return false, failure(diagnostic.CodeUnavailable, "Cannot inspect native SF representors", err)
	}
	for _, entry := range entries {
		link := filepath.Join(root, "class/net", entry.Name())
		pci, err := filepath.EvalSymlinks(filepath.Join(link, "device"))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return false, failure(diagnostic.CodeUnavailable, "Cannot resolve native SF representor device", err)
		}
		if pci != parent {
			continue
		}
		port, err := os.ReadFile(filepath.Join(link, "phys_port_name")) // #nosec G304 -- The sysfs root is caller-controlled; interface names come from ReadDir and the attribute is fixed.
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return false, failure(diagnostic.CodeUnavailable, "Cannot read native SF representor identity", err)
		}
		identity := nativeSFPort.FindStringSubmatch(strings.TrimSpace(string(port)))
		if identity != nil && identity[1] == number {
			return true, nil
		}
	}
	return false, nil
}
