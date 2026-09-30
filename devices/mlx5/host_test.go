// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mlx5_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/nvidia-dev/vmctl/internal/clients/godevice"
	"github.com/nvidia-dev/vmctl/internal/devicecore"
	"github.com/nvidia-dev/vmctl/internal/devicecore/transport"
	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/internal/subprocess"
)

func TestHostCommandThroughNativeDMA(t *testing.T) {
	source, err := filepath.Abs("testdata/host")
	if err != nil {
		t.Fatal(err)
	}
	directory := t.TempDir()
	library := filepath.Join(directory, "mlx5.so")
	if err := godevice.Build(t.Context(), source, library); err != nil {
		t.Fatal(err)
	}
	// Metadata generation must not parse profiling configuration or listen.
	data, err := subprocess.Output(t.Context(), subprocess.Spec{Operation: "generate mlx5 host descriptor", Executable: "go", Arguments: []string{"run", "-buildvcs=false", "."}, Directory: source, Environment: []string{"VM_MLX5_PPROF=invalid-during-metadata"}})
	if err != nil {
		t.Fatal(err)
	}
	var descriptor domain.DeviceDescriptor
	if err := json.Unmarshal(data, &descriptor); err != nil {
		t.Fatal(err)
	}
	if descriptor.ABI != 2 || len(descriptor.Ports) != 1 {
		t.Fatalf("descriptor: %s", data)
	}
	endpoint := descriptor.Ports["host"]
	if !endpoint.DMA || endpoint.PCI.VendorID != 0x15b3 || endpoint.PCI.DeviceID != 0xa2d6 || endpoint.PCI.ClassID != 0x0200 || !endpoint.NoINTx || endpoint.MSIXVectors != 228 || len(endpoint.BARs) != 1 || endpoint.BARs[0] != 1<<20 {
		t.Fatalf("PF bring-up declaration: %+v", endpoint)
	}
	launch, err := json.Marshal(devicecore.Configuration{Configuration: transport.Configuration{Port: "host"}, Interface: &endpoint})
	if err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(directory, "launch.json")
	if err := os.WriteFile(config, launch, 0600); err != nil {
		t.Fatal(err)
	}
	probe := filepath.Join(directory, "probe")
	if err := subprocess.Run(t.Context(), subprocess.Spec{Operation: "compile mlx5 command probe", Executable: "cc", Arguments: []string{"-Wall", "-Wextra", "-Werror", "-o", probe, "testdata/command.c", "-ldl"}, CaptureOutput: true}); err != nil {
		t.Fatal(err)
	}
	if err := subprocess.Run(t.Context(), subprocess.Spec{Operation: "exercise mlx5 host DMA commands", Executable: probe, Arguments: []string{library, config, "0"}, CaptureOutput: true}); err != nil {
		t.Fatal(err)
	}
	t.Run("shared library profiling", func(t *testing.T) {
		testNativeProfiling(t, library, config)
	})
}

// TestSecondPhysicalPortIsAnIndependentPF proves the DPU's second physical
// port (p1) is declared as its own real mlx5 PCI function, matching real
// dual-port BlueField hardware. dpu-agent's PF enumeration treats one PCI
// function's num_ports as one physical port each: a single function
// advertising two physical ports was miscounted as "multiple DPUs found".
//
// It also proves the PCI vendor-specific capability (VSC) is present. Real
// mlxprivhost identifies BlueField hardware by reading a chip device-ID
// register through the VSC, not through PCI vendor:device ID; without the
// capability, mlx5_core's own kernel probe fails first, before mlxprivhost
// ever runs (reproduced live via dmesg: "mlx5_pci_vsc_init: Failed to get
// valid vendor specific ID", "probe of 0000:02:00.0 failed").
//
// It also proves this PF gets the same control/SF-bearing shape as dpu
// (VPD, control BAR, SF BAR), not a bare stub. Real mlx5_core's
// eswitch-manager check requires a nonzero vport count, which only exists
// once host functions are configured; a bare PF with no VFs/SFs genuinely
// has nothing to switch, so real hardware's eswitch mode transition rejects
// it (reproduced live: `devlink dev eswitch set ... mode switchdev` failed
// with "Operation not supported" and issued zero commands to the mock,
// before the SF/host-functions wiring below was added). Its packet peer is
// still deliberately absent: it always reports link down, like an unplugged
// cable, independent of this PCI/eswitch capability. Full eswitch-manager
// identity requires a live server peer to configure (see
// devices/mlx5/standalone/vm-eswitch-debug.yaml for live verification); this
// isolated harness has none, so eswitch_manager reads back unset here, same
// as the isolated host fixture below.
func TestSecondPhysicalPortIsAnIndependentPF(t *testing.T) {
	source, err := filepath.Abs("testdata/dpu-b")
	if err != nil {
		t.Fatal(err)
	}
	directory := t.TempDir()
	library := filepath.Join(directory, "mlx5.so")
	if err := godevice.Build(t.Context(), source, library); err != nil {
		t.Fatal(err)
	}
	data, err := subprocess.Output(t.Context(), subprocess.Spec{Operation: "generate mlx5 second-port descriptor", Executable: "go", Arguments: []string{"run", "-buildvcs=false", "."}, Directory: source})
	if err != nil {
		t.Fatal(err)
	}
	var descriptor domain.DeviceDescriptor
	if err := json.Unmarshal(data, &descriptor); err != nil {
		t.Fatal(err)
	}
	if len(descriptor.Ports) != 1 {
		t.Fatalf("descriptor: %s", data)
	}
	endpoint := descriptor.Ports["dpu-b"]
	if !endpoint.DMA || endpoint.PCI.VendorID != 0x15b3 || endpoint.PCI.DeviceID != 0xa2d6 || endpoint.PCI.ClassID != 0x0200 ||
		len(endpoint.BARs) != 3 || endpoint.BARs[0] != 1<<20 || endpoint.PCIVPDBytes == 0 || !endpoint.DeferredReady {
		t.Fatalf("second physical port must have the same control/SF-bearing shape as dpu: %+v", endpoint)
	}
	if endpoint.PCIVendorBytes != 24 {
		t.Fatalf("second physical port must declare the PCI vendor-specific capability mlxprivhost reads: %+v", endpoint)
	}
	launch, err := json.Marshal(devicecore.Configuration{Configuration: transport.Configuration{Port: "dpu-b"}, Interface: &endpoint})
	if err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(directory, "launch.json")
	if err := os.WriteFile(config, launch, 0600); err != nil {
		t.Fatal(err)
	}
	probe := filepath.Join(directory, "probe")
	if err := subprocess.Run(t.Context(), subprocess.Spec{Operation: "compile mlx5 command probe", Executable: "cc", Arguments: []string{"-Wall", "-Wextra", "-Werror", "-o", probe, "testdata/command.c", "-ldl"}, CaptureOutput: true}); err != nil {
		t.Fatal(err)
	}
	if err := subprocess.Run(t.Context(), subprocess.Spec{Operation: "exercise mlx5 second-port DMA commands", Executable: probe, Arguments: []string{library, config, "0"}, CaptureOutput: true}); err != nil {
		t.Fatal(err)
	}
}

func TestStandaloneControlAttachmentABI(t *testing.T) {
	source, err := filepath.Abs("testdata/control")
	if err != nil {
		t.Fatal(err)
	}
	directory := t.TempDir()
	library := filepath.Join(directory, "mlx5.so")
	if err := godevice.Build(t.Context(), source, library); err != nil {
		t.Fatal(err)
	}
	data, err := subprocess.Output(t.Context(), subprocess.Spec{Operation: "generate control device descriptor", Executable: "go", Arguments: []string{"run", "-buildvcs=false", "."}, Directory: source})
	if err != nil {
		t.Fatal(err)
	}
	var descriptor domain.DeviceDescriptor
	if err := json.Unmarshal(data, &descriptor); err != nil {
		t.Fatal(err)
	}
	if len(descriptor.Ports) != 3 || len(descriptor.Ports["host"].BARs) != 2 || !descriptor.Ports["host"].DMA ||
		len(descriptor.Ports["dpu"].BARs) != 3 || !descriptor.Ports["dpu"].DMA ||
		len(descriptor.Ports["server"].BARs) != 3 || descriptor.Ports["server"].DMA || descriptor.Ports["server"].PCI.DeviceID != 0x11f2 {
		t.Fatalf("control declaration: %s", data)
	}
	if descriptor.Ports["host"].PCIVPDBytes != 128 || descriptor.Ports["dpu"].PCIVPDBytes != 128 || descriptor.Ports["server"].PCIVPDBytes != 0 {
		t.Fatalf("board VPD must be declared on both clients: %s", data)
	}
	args := []string{library}
	for _, port := range []string{"host", "dpu", "server"} {
		endpoint := descriptor.Ports[port]
		stateDirectory := ""
		if descriptor.Filesystem {
			stateDirectory = t.TempDir()
			if err := os.Chmod(stateDirectory, 0700); err != nil {
				t.Fatal(err)
			}
		}
		launch, err := json.Marshal(devicecore.Configuration{Configuration: transport.Configuration{Port: port}, Interface: &endpoint, Filesystem: stateDirectory})
		if err != nil {
			t.Fatal(err)
		}
		config := filepath.Join(directory, port+".json")
		if err := os.WriteFile(config, launch, 0600); err != nil {
			t.Fatal(err)
		}
		args = append(args, config)
	}
	probe := filepath.Join(directory, "probe")
	if err := subprocess.Run(t.Context(), subprocess.Spec{Operation: "compile control BAR probe", Executable: "cc", Arguments: []string{"-Wall", "-Wextra", "-Werror", "-o", probe, "testdata/control.c", "-ldl"}, CaptureOutput: true}); err != nil {
		t.Fatal(err)
	}
	if err := subprocess.Run(t.Context(), subprocess.Spec{Operation: "exercise native control BARs", Executable: probe, Arguments: args, CaptureOutput: true}); err != nil {
		t.Fatal(err)
	}
	t.Run("shared persistent VPD", func(t *testing.T) {
		testNativeVPD(t, library, descriptor)
	})
}
