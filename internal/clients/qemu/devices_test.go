// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package qemu

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNativeDeviceUsesPCIAndPrivateLaunchFile(t *testing.T) {
	r := StartRequest{Architecture: "x86_64", CPUs: 1, MemoryMiB: 512, Devices: []NativeDevice{{Library: "/devices/a,b.so", VendorID: 5555, DeviceID: 49875, BARSize: 1 << 20}}}
	_, args, err := commandForHost(r, Runtime{PIDFile: "/run/vm/one/qemu.pid"}, "amd64")
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(args, " ")
	for _, want := range []string{"pcie-root-port,id=vm-native-port", "vmctl-pci,id=vm-native-device", "library=/devices/a,,b.so", "config=/run/vm/one/device-0.json", "vendor-id=5555,device-id=49875,bar-size=1048576"} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing %s", want)
		}
	}
	for _, forbidden := range []string{"virtio-serial", "vfio-user", "private_key", "certificate"} {
		if strings.Contains(joined, forbidden) {
			t.Errorf("unexpected %s", forbidden)
		}
	}
	path := t.TempDir()
	dir, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := dir.Close(); err != nil {
			t.Error(err)
		}
	}()
	out := filepath.Join(path, nativeConfigName(0))
	target := filepath.Join(t.TempDir(), "untouched")
	if err := os.WriteFile(target, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, out); err != nil {
		t.Fatal(err)
	}
	if err := writeDeviceConfiguration(dir, path, nativeConfigName(0), []byte("private launch data")); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(out)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("permissions=%v", info.Mode())
	}
	data, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "original" {
		t.Fatal("launch file followed a symlink")
	}
	if err := removeDeviceConfigurations(dir, path, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Fatalf("private launch file remains: %v", err)
	}
}

func TestNativeDeviceRejectsUnsupportedGuest(t *testing.T) {
	_, err := nativeDeviceArguments(StartRequest{Devices: []NativeDevice{{}}}, Runtime{}, "aarch64", "q35")
	want := "native PCI devices require at most one attachment per x86_64 q35 or aarch64 virt guest"
	if err == nil || err.Error() != want {
		t.Fatalf("error=%v", err)
	}
}
