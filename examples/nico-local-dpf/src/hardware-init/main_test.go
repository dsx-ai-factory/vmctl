// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/nvidia-dev/vmctl/examples/nico-local-dpf/src/internal/hardwarestate"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
)

func TestValidatePersistedSFStateDoesNotClearInventory(t *testing.T) {
	directory := t.TempDir()
	want := []hardwarestate.SF{{
		Key: "pci/0000:03:00.0/229383", Netdev: "sf7",
		AuxDev: "mlx5_core.sf.7", Device: "0000:03:00.0", Number: 7,
	}}
	if err := hardwarestate.SaveSFs(directory, want); err != nil {
		t.Fatalf("save SF state: %v", err)
	}
	if err := validatePersistedSFState(directory); err != nil {
		t.Fatalf("validatePersistedSFState() error = %v", err)
	}
	got, err := hardwarestate.LoadSFs(directory)
	if err != nil {
		t.Fatalf("load SF state: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("SF state = %#v, want %#v", got, want)
	}
}

func TestDetachModeledSysfsAllowsFirstStartAndCleansRestartMounts(t *testing.T) {
	var targets []string
	unmount := func(target string, flags int) error {
		if flags != 0 {
			t.Fatalf("unmount flags = %d, want 0", flags)
		}
		targets = append(targets, target)
		if target == "/sys/bus/auxiliary/devices" {
			return unix.EINVAL
		}
		return nil
	}

	if err := detachModeledSysfs("/sys/devices/example/net/p0", unmount); err != nil {
		t.Fatalf("detachModeledSysfs() error = %v", err)
	}
	want := []string{
		"/sys/devices/example/net/p0",
		"/sys/bus/auxiliary/drivers",
		"/sys/bus/auxiliary/devices",
		"/sys/bus/pci/devices",
	}
	if !reflect.DeepEqual(targets, want) {
		t.Fatalf("unmount targets = %#v, want %#v", targets, want)
	}
}

func TestDetachModeledSysfsReturnsUnmountFailure(t *testing.T) {
	want := errors.New("permission denied")
	err := detachModeledSysfs("/sys/devices/example/net/p0", func(string, int) error {
		return want
	})
	if !errors.Is(err, want) {
		t.Fatalf("detachModeledSysfs() error = %v, want wrapped %v", err, want)
	}
}

func TestNetdevAttributeUnavailableAllowsDownCarrier(t *testing.T) {
	err := &os.PathError{Op: "read", Path: "/sys/class/net/p0/carrier", Err: unix.EINVAL}
	if !netdevAttributeUnavailable("carrier", err) {
		t.Fatal("down netdev carrier must be treated as an unavailable optional attribute")
	}
	if netdevAttributeUnavailable("address", err) {
		t.Fatal("EINVAL for a required netdev attribute must remain an error")
	}
}

func TestWritePCIIdentityModelsBlueField3AndSerialNumber(t *testing.T) {
	directory := t.TempDir()
	const serial = "MT020000010003"

	if err := writePCIIdentity(directory, serial); err != nil {
		t.Fatalf("writePCIIdentity() error = %v", err)
	}
	deviceID, err := os.ReadFile(filepath.Join(directory, "device"))
	if err != nil {
		t.Fatalf("read device ID: %v", err)
	}
	if string(deviceID) != blueField3ID {
		t.Fatalf("device ID = %q, want %q", deviceID, blueField3ID)
	}
	for name, want := range map[string]string{
		"class":            ethernetClassID,
		"modalias":         blueField3Modalias,
		"subsystem_device": blueField3ID,
		"subsystem_vendor": mellanoxVendorID,
		"vendor":           mellanoxVendorID,
	} {
		contents, err := os.ReadFile(filepath.Join(directory, name))
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		if string(contents) != want {
			t.Fatalf("%s = %q, want %q", name, contents, want)
		}
	}
	driver, err := os.Readlink(filepath.Join(directory, "driver"))
	if err != nil {
		t.Fatalf("read driver link: %v", err)
	}
	if driver != "/sys/bus/pci/drivers/mlx5_core" {
		t.Fatalf("driver link = %q", driver)
	}
	vpd, err := os.ReadFile(filepath.Join(directory, "vpd"))
	if err != nil {
		t.Fatalf("read VPD: %v", err)
	}
	wantVPD := append([]byte{0x90, 17, 0, 'S', 'N', 14}, []byte(serial)...)
	wantVPD = append(wantVPD, 0x78)
	if !bytes.Equal(vpd, wantVPD) {
		t.Fatalf("VPD = %v, want %v", vpd, wantVPD)
	}
}

func TestWritePCIIdentityRequiresSerialNumber(t *testing.T) {
	if err := writePCIIdentity(t.TempDir(), " \n\t"); err == nil {
		t.Fatal("writePCIIdentity() error = nil, want missing serial error")
	}
}

func TestCreateMSTDevicePersistsFactoryMAC(t *testing.T) {
	directory := t.TempDir()
	if err := createMSTDevice(directory, "02:00:00:01:00:02"); err != nil {
		t.Fatalf("createMSTDevice() error = %v", err)
	}
	contents, err := os.ReadFile(filepath.Join(directory, "mt41692_pciconf0"))
	if err != nil {
		t.Fatalf("read modeled MST device: %v", err)
	}
	if string(contents) != "02:00:00:01:00:02\n" {
		t.Fatalf("modeled MST state = %q", contents)
	}
}

func TestCreateMSTDeviceRejectsInvalidFactoryMAC(t *testing.T) {
	if err := createMSTDevice(t.TempDir(), "not-a-mac"); err == nil {
		t.Fatal("createMSTDevice() error = nil, want invalid factory MAC error")
	}
}

func TestPrepareSFDriverReplacesMirrorWithoutWritingThroughToKernel(t *testing.T) {
	root := t.TempDir()
	original := filepath.Join(root, "original")
	if err := os.Mkdir(original, 0o755); err != nil {
		t.Fatal(err)
	}
	control := filepath.Join(original, "bind")
	if err := os.WriteFile(control, []byte("kernel control"), 0o644); err != nil {
		t.Fatal(err)
	}
	driver := filepath.Join(root, "mlx5_core.sf")
	if err := os.Symlink(original, driver); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := prepareSFDriver(driver); err != nil {
			t.Fatal(err)
		}
		info, err := os.Lstat(driver)
		if err != nil {
			t.Fatal(err)
		}
		if !info.IsDir() {
			t.Fatal("modeled SF driver is still a symlink; mounting the mirror makes it self-referential")
		}
		if err := os.WriteFile(filepath.Join(driver, "bind"), []byte("mlx5_core.sf.7"), 0o644); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(control)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != "kernel control" {
			t.Fatalf("real driver control was changed: %q", got)
		}
	}
}

func TestRestorePhysicalP0BringsRebootedUplinkUp(t *testing.T) {
	up := false
	err := restorePhysicalP0(func(name string, args ...string) error {
		if name != "ip" || !reflect.DeepEqual(args, []string{"link", "set", "dev", "p0", "up"}) {
			t.Fatalf("unexpected physical link operation: %s %v", name, args)
		}
		up = true
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !up {
		t.Fatal("rebooted p0 remains down before its modeled sysfs hides it from networkd")
	}
}

func TestRestorePhysicalP0PreservesFailure(t *testing.T) {
	want := errors.New("permission denied")
	err := restorePhysicalP0(func(string, ...string) error { return want })
	if !errors.Is(err, want) || !diagnostic.IsCode(err, diagnostic.CodeUnavailable) {
		t.Fatalf("restore error = %v, want classified and wrapped %v", err, want)
	}
	const message = "Cannot restore the physical DPU uplink\n  interface: p0\n  system error: permission denied"
	if err.Error() != message {
		t.Fatalf("restore error = %q, want %q", err.Error(), message)
	}
}
