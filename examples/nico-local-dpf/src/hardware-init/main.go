// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// hardware-init presents the sysfs and MST firmware boundaries that BlueField
// software expects while retaining real Linux netdevs for the dataplane.
package main

import (
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/nvidia-dev/vmctl/examples/nico-local-dpf/src/internal/hardwarestate"
)

const (
	defaultSysfsRoot = "/run/nico-local-hardware-sysfs"
	physicalDevice   = "0000:03:00.0"
)

func main() {
	if err := run(os.Getenv); err != nil {
		log.Printf("hardware-init: %v", err)
		os.Exit(1)
	}
}

func run(getenv func(string) string) error {
	if _, err := os.Stat("/sys/class/net/p0"); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return fmt.Errorf("inspect physical DPU port p0: %w", err)
	}
	root := getenv("NICO_LOCAL_HARDWARE_SYSFS_ROOT")
	if root == "" {
		root = defaultSysfsRoot
	}
	stateDirectory := getenv("NICO_LOCAL_HARDWARE_STATE_DIR")
	if stateDirectory == "" {
		stateDirectory = hardwarestate.DefaultDirectory
	}
	if err := hardwarestate.SaveSFs(stateDirectory, []hardwarestate.SF{}); err != nil {
		return err
	}
	if err := createMSTDevice(); err != nil {
		return err
	}
	if err := prepareP0(root); err != nil {
		return err
	}
	if err := preparePCIDevices(root); err != nil {
		return err
	}
	if err := prepareAuxiliaryBus(root); err != nil {
		return err
	}
	return nil
}

func createMSTDevice() error {
	if err := os.MkdirAll("/dev/mst", 0o755); err != nil {
		return fmt.Errorf("create modeled MST directory: %w", err)
	}
	file, err := os.OpenFile("/dev/mst/mt41692_pciconf0", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return fmt.Errorf("create modeled MST device: %w", err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("close modeled MST device: %w", err)
	}
	return nil
}

func prepareP0(root string) error {
	p0 := filepath.Join(root, "p0")
	if err := os.RemoveAll(p0); err != nil {
		return fmt.Errorf("reset modeled p0 sysfs: %w", err)
	}
	if err := os.MkdirAll(filepath.Join(p0, "smart_nic"), 0o755); err != nil {
		return fmt.Errorf("create modeled p0 sysfs: %w", err)
	}
	for _, name := range []string{"address", "ifindex", "iflink", "mtu", "operstate", "type", "carrier", "dev_id", "dev_port"} {
		value, err := os.ReadFile(filepath.Join("/sys/class/net/p0", name))
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return fmt.Errorf("read p0 sysfs attribute %s: %w", name, err)
		}
		if err := os.WriteFile(filepath.Join(p0, name), value, 0o644); err != nil {
			return fmt.Errorf("write modeled p0 sysfs attribute %s: %w", name, err)
		}
	}
	for name, value := range map[string]string{
		"phys_port_name": "p0\n",
		"phys_switch_id": "020000000001\n",
	} {
		if err := os.WriteFile(filepath.Join(p0, name), []byte(value), 0o644); err != nil {
			return fmt.Errorf("write modeled p0 sysfs attribute %s: %w", name, err)
		}
	}
	if err := os.Symlink("/sys/bus/pci/devices/"+physicalDevice, filepath.Join(p0, "device")); err != nil {
		return fmt.Errorf("create modeled p0 device link: %w", err)
	}
	resolved, err := filepath.EvalSymlinks("/sys/class/net/p0")
	if err != nil {
		return fmt.Errorf("resolve physical p0 sysfs directory: %w", err)
	}
	if err := unix.Mount(p0, resolved, "", unix.MS_BIND|unix.MS_REC, ""); err != nil {
		return fmt.Errorf("attach modeled p0 sysfs: %w", err)
	}
	return nil
}

func preparePCIDevices(root string) error {
	source := filepath.Join(root, "pci", "devices")
	if err := mirrorSymlinkDirectory("/sys/bus/pci/devices", source); err != nil {
		return err
	}
	fakeDevice := filepath.Join(source, physicalDevice, "net")
	if err := os.MkdirAll(fakeDevice, 0o755); err != nil {
		return fmt.Errorf("create modeled BlueField PCI device: %w", err)
	}
	if err := os.Symlink("/sys/class/net/p0", filepath.Join(fakeDevice, "p0")); err != nil {
		return fmt.Errorf("link modeled BlueField PCI device to p0: %w", err)
	}
	if err := unix.Mount(source, "/sys/bus/pci/devices", "", unix.MS_BIND|unix.MS_REC, ""); err != nil {
		return fmt.Errorf("attach modeled PCI devices: %w", err)
	}
	return nil
}

func prepareAuxiliaryBus(root string) error {
	devices := filepath.Join(root, "auxiliary", "devices")
	drivers := filepath.Join(root, "auxiliary", "drivers")
	if err := mirrorSymlinkDirectory("/sys/bus/auxiliary/devices", devices); err != nil {
		return err
	}
	if err := mirrorSymlinkDirectory("/sys/bus/auxiliary/drivers", drivers); err != nil {
		return err
	}
	driver := filepath.Join(drivers, "mlx5_core.sf")
	if err := os.MkdirAll(driver, 0o755); err != nil {
		return fmt.Errorf("create modeled SF driver: %w", err)
	}
	if err := os.WriteFile(filepath.Join(driver, "bind"), nil, 0o644); err != nil {
		return fmt.Errorf("create modeled SF bind control: %w", err)
	}
	for source, target := range map[string]string{
		devices: "/sys/bus/auxiliary/devices",
		drivers: "/sys/bus/auxiliary/drivers",
	} {
		if err := unix.Mount(source, target, "", unix.MS_BIND|unix.MS_REC, ""); err != nil {
			return fmt.Errorf("attach modeled auxiliary sysfs at %s: %w", target, err)
		}
	}
	return nil
}

func mirrorSymlinkDirectory(original, mirror string) error {
	if err := os.RemoveAll(mirror); err != nil {
		return fmt.Errorf("reset modeled sysfs mirror %s: %w", mirror, err)
	}
	if err := os.MkdirAll(mirror, 0o755); err != nil {
		return fmt.Errorf("create modeled sysfs mirror %s: %w", mirror, err)
	}
	entries, err := os.ReadDir(original)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read sysfs directory %s: %w", original, err)
	}
	for _, entry := range entries {
		resolved, err := filepath.EvalSymlinks(filepath.Join(original, entry.Name()))
		if err != nil {
			return fmt.Errorf("resolve sysfs entry %s: %w", entry.Name(), err)
		}
		if !strings.HasPrefix(resolved, "/sys/") {
			return fmt.Errorf("sysfs entry %s resolved outside sysfs", entry.Name())
		}
		if err := os.Symlink(resolved, filepath.Join(mirror, entry.Name())); err != nil {
			return fmt.Errorf("mirror sysfs entry %s: %w", entry.Name(), err)
		}
	}
	return nil
}
