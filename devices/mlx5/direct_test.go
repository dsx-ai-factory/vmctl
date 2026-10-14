// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mlx5_test

import (
	"encoding/json"
	"errors"
	"github.com/nvidia-dev/vmctl/internal/clients/godevice"
	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/internal/subprocess"
	"os"
	"path/filepath"
	"testing"
)

func TestDirectFirmwareReadinessBeforeVFEnumeration(t *testing.T) {
	source, err := filepath.Abs("testdata/direct")
	if err != nil {
		t.Fatal(err)
	}
	library := filepath.Join(t.TempDir(), "direct.so")
	if err := godevice.Build(t.Context(), source, library); err != nil {
		t.Fatal(err)
	}
	data, err := subprocess.Output(t.Context(), subprocess.Spec{Operation: "describe direct mlx5 readiness fixture", Executable: "go", Arguments: []string{"run", "."}, Directory: source})
	if err != nil {
		t.Fatal(err)
	}
	var descriptor domain.DeviceDescriptor
	if err := json.Unmarshal(data, &descriptor); err != nil {
		t.Fatal(err)
	}
	t.Run("dual-port", func(t *testing.T) { testNativeVPD(t, library, descriptor) })
	delete(descriptor.Ports, "dpu-b")
	t.Run("single-port", func(t *testing.T) { testNativeVPD(t, library, descriptor) })
}

func TestDirectDualPortNativeAuthority(t *testing.T) {
	if _, err := os.Stat("internal/optionrom/rom/15b3a2dc.efirom"); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			t.Skip("build the generated ARM64 ROM with cmd/mlx5-device-uefi/build-rom.sh to run native direct-device integration")
		}
		t.Fatal(err)
	}
	source, err := filepath.Abs("cmd/mlx5-direct")
	if err != nil {
		t.Fatal(err)
	}
	library := filepath.Join(t.TempDir(), "direct.so")
	if err := godevice.Build(t.Context(), source, library); err != nil {
		t.Fatal(err)
	}
	data, err := subprocess.Output(t.Context(), subprocess.Spec{Operation: "describe direct mlx5", Executable: "go", Arguments: []string{"run", "."}, Directory: source})
	if err != nil {
		t.Fatal(err)
	}
	var descriptor domain.DeviceDescriptor
	if err := json.Unmarshal(data, &descriptor); err != nil {
		t.Fatal(err)
	}
	if len(descriptor.Ports) != 3 || !descriptor.Filesystem || !descriptor.Ports["dpu"].Network || !descriptor.Ports["dpu-b"].Network || descriptor.Ports["host"].Network {
		t.Fatalf("descriptor: %s", data)
	}
	if descriptor.Ports["host"].PCIROMBytes == 0 || descriptor.Ports["dpu"].PCIROMBytes != 0 || descriptor.Ports["dpu-b"].PCIROMBytes != 0 {
		t.Fatalf("ARM64 boot ROM must be present only on the host: %s", data)
	}
	for _, port := range []string{"host", "dpu", "dpu-b"} {
		if descriptor.Ports[port].PCI.VendorID != 0x15b3 || descriptor.Ports[port].PCI.DeviceID != 0xa2dc {
			t.Fatalf("%s must expose the BlueField-3 PF identity: %+v", port, descriptor.Ports[port].PCI)
		}
	}
	legacyData, err := subprocess.Output(t.Context(), subprocess.Spec{Operation: "describe UEFI mlx5", Executable: "go", Arguments: []string{"run", "../mlx5-device-uefi"}, Directory: source})
	if err != nil {
		t.Fatal(err)
	}
	var legacy domain.DeviceDescriptor
	if err := json.Unmarshal(legacyData, &legacy); err != nil {
		t.Fatal(err)
	}
	if legacy.Ports["host"].PCIROMBytes != descriptor.Ports["host"].PCIROMBytes {
		t.Fatal("consolidated and legacy UEFI packages expose different ROM sizes")
	}
	t.Run("dual-port", func(t *testing.T) { testNativeVPD(t, library, descriptor) })
	// The second physical port is optional for existing single-uplink stacks.
	delete(descriptor.Ports, "dpu-b")
	t.Run("single-port", func(t *testing.T) { testNativeVPD(t, library, descriptor) })
}
