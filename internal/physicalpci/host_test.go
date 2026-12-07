// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package physicalpci

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NVIDIA/vmctl/internal/domain"
)

func writeTest(t *testing.T, path, value string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(value), 0600); err != nil {
		t.Fatal(err)
	}
}
func linkTest(t *testing.T, target, path string) {
	t.Helper()
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
}
func fakeHost(t *testing.T) (Host, []domain.PhysicalDeviceAttachment) {
	t.Helper()
	h := Host{BootID: func() (string, error) { return "original-boot", nil }, Sysfs: filepath.Join(t.TempDir(), "sys"), Dev: filepath.Join(t.TempDir(), "dev")}
	devices := []domain.PhysicalDeviceAttachment{{Name: "gpu", HostPCIAddress: "0000:41:00.0"}, {Name: "audio", HostPCIAddress: "0000:41:00.1"}}
	group := filepath.Join(h.sysfs(), "kernel/iommu_groups/29")
	for _, d := range devices {
		writeTest(t, filepath.Join(h.device(d.HostPCIAddress), "driver_override"), "(null)\n")
		writeTest(t, filepath.Join(group, "devices", d.HostPCIAddress), "")
		linkTest(t, group, filepath.Join(h.device(d.HostPCIAddress), "iommu_group"))
	}
	writeTest(t, filepath.Join(h.sysfs(), "bus/pci/drivers/vfio-pci/bind"), "")
	writeTest(t, filepath.Join(h.sysfs(), "bus/pci/drivers/vfio-pci/unbind"), "")
	writeTest(t, filepath.Join(h.dev(), "vfio/vfio"), "")
	writeTest(t, filepath.Join(h.dev(), "vfio/29"), "")
	h.Write = func(path, value string) error {
		if strings.HasSuffix(path, "/vfio-pci/bind") {
			return os.Symlink(filepath.Dir(path), filepath.Join(h.device(value), "driver"))
		}
		if strings.HasSuffix(path, "/vfio-pci/unbind") {
			return os.Remove(filepath.Join(h.device(value), "driver"))
		}
		return os.WriteFile(path, []byte(value), 0600)
	}
	return h, devices
}
func TestBindingPlanAndReleaseRestoreOriginalOverride(t *testing.T) {
	h, devices := fakeHost(t)
	writeTest(t, filepath.Join(h.device(devices[0].HostPCIAddress), "driver_override"), "custom\n")
	plan, err := h.Plan(devices)
	if err != nil {
		t.Fatal(err)
	}
	if !plan[0].RestoreUnbound || plan[0].DriverOverride != "custom" || plan[1].DriverOverride != "" {
		t.Fatalf("invalid restore plan: %+v", plan)
	}
	if driver, err := h.driver(devices[0].HostPCIAddress); err != nil || driver != "" {
		t.Fatalf("plan mutated driver: %s %v", driver, err)
	}
	if err := h.Bind(plan); err != nil {
		t.Fatal(err)
	}
	// Replanning after a daemon crash must preserve the original restore record.
	recovered, err := h.Plan(plan)
	if err != nil {
		t.Fatal(err)
	}
	if recovered[0].DriverOverride != "custom" || !recovered[0].RestoreUnbound {
		t.Fatal("recovery lost ownership")
	}
	for range 2 {
		if err := h.Release(recovered); err != nil {
			t.Fatal(err)
		}
	}
	for i, d := range devices {
		driver, err := h.driver(d.HostPCIAddress)
		if err != nil || driver != "" {
			t.Fatalf("driver=%s error=%v", driver, err)
		}
		got, err := os.ReadFile(filepath.Join(h.device(d.HostPCIAddress), "driver_override"))
		if err != nil {
			t.Fatal(err)
		}
		want := "\n"
		if i == 0 {
			want = "custom\n"
		}
		if string(got) != want {
			t.Fatalf("override=%q want=%q", got, want)
		}
	}
}
func TestPreboundVFIOIsPreserved(t *testing.T) {
	h, devices := fakeHost(t)
	for _, d := range devices {
		linkTest(t, filepath.Join(h.sysfs(), "bus/pci/drivers/vfio-pci"), filepath.Join(h.device(d.HostPCIAddress), "driver"))
	}
	plan, err := h.Plan(devices)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range plan {
		if d.RestoreUnbound {
			t.Fatal("claimed preexisting VFIO binding")
		}
	}
	h.Write = func(string, string) error { t.Fatal("changed preexisting binding"); return nil }
	if err := h.Bind(plan); err != nil {
		t.Fatal(err)
	}
	if err := h.Release(plan); err != nil {
		t.Fatal(err)
	}
}
func TestEligibilityErrorsAndCause(t *testing.T) {
	t.Run("incomplete group", func(t *testing.T) {
		h, devices := fakeHost(t)
		_, err := h.Plan(devices[:1])
		want := "IOMMU group is not assigned entirely to one VM\n  host PCI address: 0000:41:00.0\n  IOMMU group: 29\n  unassigned PCI function: 0000:41:00.1\n  hint: declare and attach every function in the group to this VM or choose another group"
		if err == nil || err.Error() != want {
			t.Fatalf("got %v; want %s", err, want)
		}
	})
	t.Run("driver held", func(t *testing.T) {
		h, devices := fakeHost(t)
		linkTest(t, "/drivers/nvidia", filepath.Join(h.device(devices[0].HostPCIAddress), "driver"))
		_, err := h.Plan(devices)
		want := "host PCI device is held by a driver\n  host PCI address: 0000:41:00.0\n  host driver: nvidia\n  hint: release the device from its host driver before assigning it to a VM"
		if err == nil || err.Error() != want {
			t.Fatalf("got %v; want %s", err, want)
		}
	})
	t.Run("bind failure", func(t *testing.T) {
		h, devices := fakeHost(t)
		plan, err := h.Plan(devices)
		if err != nil {
			t.Fatal(err)
		}
		h.Write = func(string, string) error { return os.ErrPermission }
		err = h.Bind(plan)
		if !errors.Is(err, os.ErrPermission) {
			t.Fatalf("cause lost: %v", err)
		}
	})
	t.Run("VFIO access", func(t *testing.T) {
		h, devices := fakeHost(t)
		plan, err := h.Plan(devices)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(filepath.Join(h.dev(), "vfio/29")); err != nil {
			t.Fatal(err)
		}
		err = h.Bind(plan)
		if !errors.Is(err, os.ErrNotExist) || !strings.Contains(err.Error(), "VFIO device cannot be opened") {
			t.Fatal(err)
		}
		if err := h.Release(plan); err != nil {
			t.Fatal(err)
		}
	})
}
func TestPCIAddressValidation(t *testing.T) {
	for _, address := range []string{"", "41:00.0", "0000:41:20.0", "0000:41:00.8", "0000:E1:00.0", "0000:41:00.0,rombar=0", "../../driver"} {
		if err := ValidateAddress(address); err == nil {
			t.Fatalf("accepted %q", address)
		}
	}
	for _, address := range []string{"0000:41:00.0", "ffff:ff:1f.7"} {
		if err := ValidateAddress(address); err != nil {
			t.Fatal(err)
		}
	}
}

func TestHostFailureDiagnostics(t *testing.T) {
	cases := []struct {
		name, summary, hint string
		setup               func(*testing.T, Host, []domain.PhysicalDeviceAttachment)
	}{
		{"missing device", "host PCI device is unavailable", "select an existing host PCI function", func(t *testing.T, h Host, d []domain.PhysicalDeviceAttachment) {
			if err := os.RemoveAll(h.device(d[0].HostPCIAddress)); err != nil {
				t.Fatal(err)
			}
		}},
		{"missing group", "host PCI device has no usable IOMMU group", "enable the host IOMMU and use an isolated PCI device", func(t *testing.T, h Host, d []domain.PhysicalDeviceAttachment) {
			if err := os.Remove(filepath.Join(h.device(d[0].HostPCIAddress), "iommu_group")); err != nil {
				t.Fatal(err)
			}
		}},
		{"group members unavailable", "IOMMU group cannot be inspected", "check IOMMU sysfs permissions", func(t *testing.T, h Host, d []domain.PhysicalDeviceAttachment) {
			if err := os.RemoveAll(filepath.Join(h.sysfs(), "kernel/iommu_groups/29/devices")); err != nil {
				t.Fatal(err)
			}
		}},
		{"empty group", "IOMMU group is empty", "check the host PCI topology", func(t *testing.T, h Host, d []domain.PhysicalDeviceAttachment) {
			for _, v := range d {
				if err := os.Remove(filepath.Join(h.sysfs(), "kernel/iommu_groups/29/devices", v.HostPCIAddress)); err != nil {
					t.Fatal(err)
				}
			}
		}},
		{"invalid driver link", "host PCI driver cannot be inspected", "check PCI sysfs permissions", func(t *testing.T, h Host, d []domain.PhysicalDeviceAttachment) {
			writeTest(t, filepath.Join(h.device(d[0].HostPCIAddress), "driver"), "invalid")
		}},
		{"missing override", "PCI driver override cannot be inspected", "check PCI sysfs permissions", func(t *testing.T, h Host, d []domain.PhysicalDeviceAttachment) {
			if err := os.Remove(filepath.Join(h.device(d[0].HostPCIAddress), "driver_override")); err != nil {
				t.Fatal(err)
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, d := fakeHost(t)
			tc.setup(t, h, d)
			_, err := h.Plan(d)
			want := tc.summary + "\n  host PCI address: 0000:41:00.0\n  hint: " + tc.hint
			if err == nil || err.Error() != want {
				t.Fatalf("got %v; want %s", err, want)
			}
		})
	}
}

func TestPartialBindingFailureCanRestoreAllFunctions(t *testing.T) {
	h, d := fakeHost(t)
	plan, err := h.Plan(d)
	if err != nil {
		t.Fatal(err)
	}
	write := h.Write
	h.Write = func(path, value string) error {
		if strings.HasSuffix(path, "/vfio-pci/bind") && value == d[1].HostPCIAddress {
			return os.ErrPermission
		}
		return write(path, value)
	}
	err = h.Bind(plan)
	want := "PCI driver binding could not be updated\n  host PCI address: 0000:41:00.1\n  hint: ensure vfio-pci is loaded and the daemon can write the PCI binding files"
	if err == nil || err.Error() != want || !errors.Is(err, os.ErrPermission) {
		t.Fatalf("got %v; want %s", err, want)
	}
	if err := h.Release(plan); err != nil {
		t.Fatal(err)
	}
	for _, v := range d {
		driver, err := h.driver(v.HostPCIAddress)
		if err != nil || driver != "" {
			t.Fatalf("leaked binding %s: %s %v", v.HostPCIAddress, driver, err)
		}
	}
}

func TestBindingAndReleaseRejectInvalidAddressBeforeHostAccess(t *testing.T) {
	host := Host{Write: func(string, string) error { t.Fatal("invalid PCI address reached host mutation"); return nil }}
	d := []domain.PhysicalDeviceAttachment{{HostPCIAddress: "../../invalid", RestoreUnbound: true}}
	want := "host PCI address is invalid\n  host PCI address: ../../invalid\n  hint: use a lowercase full PCI address such as 0000:41:00.0"
	for _, operation := range []func([]domain.PhysicalDeviceAttachment) error{host.Bind, host.Release} {
		err := operation(d)
		if err == nil || err.Error() != want {
			t.Fatalf("got %v; want %s", err, want)
		}
	}
}

func TestReleaseAfterHostRebootDoesNotTouchDevice(t *testing.T) {
	h, devices := fakeHost(t)
	plan, err := h.Plan(devices)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.Bind(plan); err != nil {
		t.Fatal(err)
	}
	// A reboot loses sysfs state and can give the function back to a host driver.
	for _, d := range devices {
		if err := os.Remove(filepath.Join(h.device(d.HostPCIAddress), "driver")); err != nil {
			t.Fatal(err)
		}
		linkTest(t, "/sys/bus/pci/drivers/nvidia", filepath.Join(h.device(d.HostPCIAddress), "driver"))
	}
	h.BootID = func() (string, error) { return "next-boot", nil }
	h.Write = func(string, string) error { t.Fatal("wrote stale restore state after reboot"); return nil }
	if err := h.Release(plan); err != nil {
		t.Fatal(err)
	}
}

func TestReleaseMissingDeviceNeedsNoSysfsRestore(t *testing.T) {
	h, devices := fakeHost(t)
	plan, err := h.Plan(devices)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range devices {
		if err := os.RemoveAll(h.device(d.HostPCIAddress)); err != nil {
			t.Fatal(err)
		}
	}
	if err := h.Release(plan); err != nil {
		t.Fatal(err)
	}
}

func TestReleaseRetainsRecordWhenBootIdentityCannotBeVerified(t *testing.T) {
	h, devices := fakeHost(t)
	plan, err := h.Plan(devices)
	if err != nil {
		t.Fatal(err)
	}
	h.BootID = func() (string, error) { return "", os.ErrPermission }
	h.Write = func(string, string) error { t.Fatal("wrote before verifying boot identity"); return nil }
	if err := h.Release(plan); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("lost boot identity error: %v", err)
	}
	// Old records have no proof of a reboot. Keep refusing a foreign driver.
	h, devices = fakeHost(t)
	devices[0].RestoreUnbound = true
	linkTest(t, "/sys/bus/pci/drivers/nvidia", filepath.Join(h.device(devices[0].HostPCIAddress), "driver"))
	err = h.Release(devices)
	if err == nil || !strings.Contains(err.Error(), "PCI driver changed before release") {
		t.Fatalf("got %v", err)
	}
}

func TestHostBootIdentityDiagnostics(t *testing.T) {
	for _, tc := range []struct {
		name, id string
		cause    error
		want     string
	}{
		{name: "empty", want: "host boot identity is empty"},
		{name: "unreadable", cause: os.ErrPermission, want: "host boot identity cannot be read\n  system error: permission denied"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := Host{BootID: func() (string, error) { return tc.id, tc.cause }}
			_, err := h.bootID()
			if err == nil || err.Error() != tc.want {
				t.Fatalf("got %v; want %s", err, tc.want)
			}
			if tc.cause != nil && !errors.Is(err, tc.cause) {
				t.Fatal("lost cause")
			}
		})
	}
}

func TestPlanReplacesRestoreEvidenceFromPreviousBoot(t *testing.T) {
	for _, prebound := range []bool{false, true} {
		t.Run(map[bool]string{false: "unbound", true: "prebound"}[prebound], func(t *testing.T) {
			h, devices := fakeHost(t)
			old, err := h.Plan(devices)
			if err != nil {
				t.Fatal(err)
			}
			h.BootID = func() (string, error) { return "next-boot", nil }
			for _, d := range devices {
				writeTest(t, filepath.Join(h.device(d.HostPCIAddress), "driver_override"), "new-override\n")
				if prebound {
					linkTest(t, "/sys/bus/pci/drivers/vfio-pci", filepath.Join(h.device(d.HostPCIAddress), "driver"))
				}
			}
			fresh, err := h.Plan(old)
			if err != nil {
				t.Fatal(err)
			}
			for _, d := range fresh {
				if prebound {
					if d.RestoreUnbound || d.RestoreBootID != "" || d.DriverOverride != "" {
						t.Fatalf("retained stale evidence: %+v", d)
					}
				} else if !d.RestoreUnbound || d.RestoreBootID != "next-boot" || d.DriverOverride != "new-override" {
					t.Fatalf("did not capture current evidence: %+v", d)
				}
			}
			if old[0].RestoreBootID != "original-boot" {
				t.Fatal("mutated caller's restore record")
			}
			if err := h.Bind(fresh); err != nil {
				t.Fatal(err)
			}
			if err := h.Release(fresh); err != nil {
				t.Fatal(err)
			}
			for _, d := range fresh {
				driver, err := h.driver(d.HostPCIAddress)
				if err != nil {
					t.Fatal(err)
				}
				if (!prebound && driver != "") || (prebound && driver != "vfio-pci") {
					t.Fatalf("wrong restored driver: %s", driver)
				}
				data, err := os.ReadFile(filepath.Join(h.device(d.HostPCIAddress), "driver_override"))
				if err != nil {
					t.Fatal(err)
				}
				if string(data) != "new-override\n" {
					t.Fatalf("restored stale override: %q", data)
				}
			}
		})
	}
}
