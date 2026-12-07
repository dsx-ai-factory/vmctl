// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

// Package physicalpci owns host PCI eligibility and reversible VFIO binding.
package physicalpci

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/NVIDIA/vmctl/internal/diagnostic"
	"github.com/NVIDIA/vmctl/internal/domain"
)

var addressPattern = regexp.MustCompile(`^[0-9a-f]{4}:[0-9a-f]{2}:[01][0-9a-f]\.[0-7]$`)

func ValidateAddress(address string) error {
	if !addressPattern.MatchString(address) {
		return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "host PCI address is invalid", Fields: []diagnostic.Field{{Label: "host PCI address", Value: address}}, Hint: "use a lowercase full PCI address such as 0000:41:00.0"}
	}
	return nil
}

type Host struct {
	// BootID replaces the kernel boot identity reader in provider tests.
	BootID func() (string, error)
	Sysfs  string
	Dev    string
	// Write replaces sysfs writes in provider tests.
	Write func(string, string) error
}

func (h Host) bootID() (string, error) {
	var id string
	var err error
	if h.BootID != nil {
		id, err = h.BootID()
	} else {
		var data []byte
		data, err = os.ReadFile("/proc/sys/kernel/random/boot_id")
		id = strings.TrimSpace(string(data))
	}
	if err != nil {
		return "", &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "host boot identity cannot be read", Cause: err}
	}
	if id == "" {
		return "", &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "host boot identity is empty"}
	}
	return id, nil
}

func (h Host) sysfs() string {
	if h.Sysfs != "" {
		return h.Sysfs
	}
	return "/sys"
}
func (h Host) dev() string {
	if h.Dev != "" {
		return h.Dev
	}
	return "/dev"
}
func (h Host) device(address string) string {
	return filepath.Join(h.sysfs(), "bus/pci/devices", address)
}
func failure(address, summary, hint string, cause error) error {
	code := diagnostic.CodeUnavailable
	if errors.Is(cause, os.ErrPermission) {
		code = diagnostic.CodePermission
	}
	return &diagnostic.Error{Code: code, Summary: summary, Fields: []diagnostic.Field{{Label: "host PCI address", Value: address}}, Hint: hint, Cause: cause}
}
func (h Host) driver(address string) (string, error) {
	path, err := os.Readlink(filepath.Join(h.device(address), "driver"))
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", failure(address, "host PCI driver cannot be inspected", "check PCI sysfs permissions", err)
	}
	return filepath.Base(path), nil
}

// Plan observes all devices before any host mutation. Its restore record must
// be committed to machine state before Bind is called.
func (h Host) Plan(devices []domain.PhysicalDeviceAttachment) ([]domain.PhysicalDeviceAttachment, error) {
	planned := append([]domain.PhysicalDeviceAttachment(nil), devices...)
	selected := make(map[string]bool)
	for _, d := range planned {
		if err := ValidateAddress(d.HostPCIAddress); err != nil {
			return nil, err
		}
		selected[d.HostPCIAddress] = true
	}
	for i := range planned {
		d := &planned[i]
		address := d.HostPCIAddress
		if _, err := os.Stat(h.device(address)); err != nil {
			return nil, failure(address, "host PCI device is unavailable", "select an existing host PCI function", err)
		}
		group, err := filepath.EvalSymlinks(filepath.Join(h.device(address), "iommu_group"))
		if err != nil {
			return nil, failure(address, "host PCI device has no usable IOMMU group", "enable the host IOMMU and use an isolated PCI device", err)
		}
		members, err := os.ReadDir(filepath.Join(group, "devices"))
		if err != nil {
			return nil, failure(address, "IOMMU group cannot be inspected", "check IOMMU sysfs permissions", err)
		}
		if len(members) == 0 {
			return nil, failure(address, "IOMMU group is empty", "check the host PCI topology", nil)
		}
		for _, member := range members {
			if !selected[member.Name()] {
				return nil, &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "IOMMU group is not assigned entirely to one VM", Fields: []diagnostic.Field{{Label: "host PCI address", Value: address}, {Label: "IOMMU group", Value: filepath.Base(group)}, {Label: "unassigned PCI function", Value: member.Name()}}, Hint: "declare and attach every function in the group to this VM or choose another group"}
			}
		}
		driver, err := h.driver(address)
		if err != nil {
			return nil, err
		}
		if driver != "" && driver != "vfio-pci" {
			return nil, &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "host PCI device is held by a driver", Fields: []diagnostic.Field{{Label: "host PCI address", Value: address}, {Label: "host driver", Value: driver}}, Hint: "release the device from its host driver before assigning it to a VM"}
		}
		if d.RestoreUnbound && d.RestoreBootID != "" {
			currentBoot, err := h.bootID()
			if err != nil {
				return nil, err
			}
			if currentBoot != d.RestoreBootID {
				// Sysfs binding state belongs to this boot. Observe it afresh
				// before persisting a new plan or making any binding changes.
				d.RestoreUnbound = false
				d.RestoreBootID = ""
				d.DriverOverride = ""
			}
		}
		if driver == "" && !d.RestoreUnbound {
			override, err := os.ReadFile(filepath.Join(h.device(address), "driver_override"))
			if err != nil {
				return nil, failure(address, "PCI driver override cannot be inspected", "check PCI sysfs permissions", err)
			}
			d.DriverOverride = strings.TrimSpace(string(override))
			if d.DriverOverride == "(null)" {
				d.DriverOverride = ""
			}
			bootID, err := h.bootID()
			if err != nil {
				return nil, err
			}
			d.RestoreBootID = bootID
			d.RestoreUnbound = true
		}
	}
	return planned, nil
}

func (h Host) write(address, path, value string) error {
	var err error
	if h.Write != nil {
		err = h.Write(path, value)
	} else {
		err = os.WriteFile(path, []byte(value), 0200)
	}
	if err != nil {
		return failure(address, "PCI driver binding could not be updated", "ensure vfio-pci is loaded and the daemon can write the PCI binding files", err)
	}
	return nil
}

func (h Host) Bind(devices []domain.PhysicalDeviceAttachment) error {
	for _, d := range devices {
		address := d.HostPCIAddress
		if err := ValidateAddress(address); err != nil {
			return err
		}
		driver, err := h.driver(address)
		if err != nil {
			return err
		}
		if driver == "vfio-pci" {
			continue
		}
		if driver != "" || !d.RestoreUnbound {
			return failure(address, "PCI driver changed before binding", "inspect the device driver and retry", nil)
		}
		if err := h.write(address, filepath.Join(h.device(address), "driver_override"), "vfio-pci\n"); err != nil {
			return err
		}
		if err := h.write(address, filepath.Join(h.sysfs(), "bus/pci/drivers/vfio-pci/bind"), address); err != nil {
			return err
		}
		driver, err = h.driver(address)
		if err != nil {
			return err
		}
		if driver != "vfio-pci" {
			return failure(address, "PCI device did not bind to vfio-pci", "inspect the device and VFIO kernel diagnostics", nil)
		}
	}
	// Open group nodes only after all functions have been bound. QEMU opens them
	// itself; this check diagnoses daemon access before process launch.
	for _, d := range devices {
		group, err := filepath.EvalSymlinks(filepath.Join(h.device(d.HostPCIAddress), "iommu_group"))
		if err != nil {
			return failure(d.HostPCIAddress, "IOMMU group changed before launch", "inspect the device and retry", err)
		}
		for _, node := range []string{"vfio", filepath.Base(group)} {
			f, err := os.OpenFile(filepath.Join(h.dev(), "vfio", node), os.O_RDWR, 0) // #nosec G304 -- node is a fixed control name or the basename of a kernel-reported IOMMU group, under the provider-owned device root
			if err != nil {
				return failure(d.HostPCIAddress, "VFIO device cannot be opened", "grant the daemon read/write access to the VFIO control and group devices", err)
			}
			if err := f.Close(); err != nil {
				return failure(d.HostPCIAddress, "VFIO device could not be closed", "check the VFIO device state", err)
			}
		}
	}
	return nil
}

// Release is idempotent and runs only after the guest process is proven absent.
// Devices that were already bound to VFIO retain their original binding.
func (h Host) Release(devices []domain.PhysicalDeviceAttachment) error {
	var result error
	for _, d := range devices {
		if !d.RestoreUnbound {
			continue
		}
		result = errors.Join(result, h.release(d))
	}
	return result
}
func (h Host) release(d domain.PhysicalDeviceAttachment) error {
	address := d.HostPCIAddress
	if err := ValidateAddress(address); err != nil {
		return err
	}
	if d.RestoreBootID != "" {
		current, err := h.bootID()
		if err != nil {
			return err
		}
		if current != d.RestoreBootID {
			return nil
		}
	}
	if _, err := os.Stat(h.device(address)); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return failure(address, "host PCI device cannot be inspected before release", "check PCI sysfs permissions", err)
	}
	driver, err := h.driver(address)
	if err != nil {
		return err
	}
	if driver != "" && driver != "vfio-pci" {
		return failure(address, "PCI driver changed before release", "inspect the device driver before retrying cleanup", nil)
	}
	if driver == "vfio-pci" {
		if err := h.write(address, filepath.Join(h.sysfs(), "bus/pci/drivers/vfio-pci/unbind"), address); err != nil {
			return err
		}
	}
	return h.write(address, filepath.Join(h.device(address), "driver_override"), d.DriverOverride+"\n")
}
