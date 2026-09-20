// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func validateTarget(target, medium string) error {
	disk, err := filepath.EvalSymlinks(target)
	if err != nil {
		return fmt.Errorf("resolve installation target: %w", err)
	}
	media, err := filepath.EvalSymlinks(medium)
	if err != nil {
		return fmt.Errorf("resolve installer medium: %w", err)
	}
	if disk == media {
		return errors.New("installation target is the installer medium")
	}
	if disk != "/dev/"+filepath.Base(disk) {
		return errors.New("installation target must be a device")
	}
	info, err := os.Stat(disk)
	if err != nil {
		return fmt.Errorf("inspect installation target: %w", err)
	}
	if info.Mode()&os.ModeDevice == 0 || info.Mode()&os.ModeCharDevice != 0 {
		return errors.New("installation target must be a block device")
	}
	mounts, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return fmt.Errorf("read installer mount table: %w", err)
	}
	return validateBlockTarget(filepath.Base(disk), "/sys/class/block", string(mounts))
}

func validateBlockTarget(name, sysroot, mounts string) error {
	if !strings.HasPrefix(name, "vd") || len(name) < 3 {
		return errors.New("installation target must be a whole virtio disk")
	}
	for _, c := range strings.TrimPrefix(name, "vd") {
		if c < 'a' || c > 'z' {
			return errors.New("installation target must be a whole virtio disk")
		}
	}
	path := filepath.Join(sysroot, name)
	if _, err := os.Stat(filepath.Join(path, "partition")); err == nil {
		return errors.New("installation target is a partition")
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("inspect target partition: %w", err)
	}
	ro, err := os.ReadFile(filepath.Join(path, "ro")) // #nosec G304 -- The path is the selected block device sysfs entry and the attribute name is fixed.
	if err != nil {
		return fmt.Errorf("inspect target write protection: %w", err)
	}
	if strings.TrimSpace(string(ro)) != "0" {
		return errors.New("installation target is read-only")
	}
	entries, err := os.ReadDir(sysroot)
	if err != nil {
		return fmt.Errorf("enumerate target partitions: %w", err)
	}
	for _, entry := range entries {
		suffix, matches := strings.CutPrefix(entry.Name(), name)
		if !matches || strings.Trim(suffix, "0123456789") != "" {
			continue
		}
		block := filepath.Join(sysroot, entry.Name())
		dev, err := os.ReadFile(filepath.Join(block, "dev")) // #nosec G304 -- Entries come from the kernel block-device directory and dev is a fixed sysfs attribute.
		if err != nil {
			return fmt.Errorf("read target device identity: %w", err)
		}
		for _, line := range strings.Split(mounts, "\n") {
			fields := strings.Fields(line)
			if len(fields) > 2 && fields[2] == strings.TrimSpace(string(dev)) {
				return errors.New("installation target or a partition is mounted")
			}
		}
		holders, err := os.ReadDir(filepath.Join(block, "holders"))
		if err != nil {
			return fmt.Errorf("inspect target users: %w", err)
		}
		if len(holders) != 0 {
			return errors.New("installation target has active block-device users")
		}
	}
	return nil
}
