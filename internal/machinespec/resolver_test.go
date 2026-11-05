// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package machinespec

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/domain"
)

func TestResolveAppliesImageAndExplicitPrecedence(t *testing.T) {
	imageReady := &domain.ProbeSpec{Provider: "ssh", Timeout: domain.ProbeDuration(time.Second), Command: []string{"ready"}}
	overrideReady := &domain.ProbeSpec{Provider: "http", Port: 8080, SuccessStatuses: []int{200}}
	input := Input{
		ID: "machine-id", Name: "node", Stack: "demo", Source: SourceStack, VsockCID: 42,
		Image: &domain.Image{
			ID: "image-id", Tag: "demo/base", Hash: "sha256:image", Arch: "x86_64",
			CPUModel: "qemu64", CPUs: 2, MemoryMiB: 1024, BootOnceNetwork: true, SSHUser: "image-user",
			Probes: &domain.ProbeRegistration{Version: 1, Readiness: imageReady},
		},
		ImageSource:  SourceStack,
		NICs:         []domain.MachineNIC{{NetworkID: "network-id", NetworkName: "service", MAC: "02:00:00:00:00:01"}},
		Publications: []domain.PortPublication{{ListenAddress: "127.0.0.1", HostPort: 8080, GuestPort: 80, Protocol: "tcp"}},
		Overrides: Overrides{
			Arch: "x86_64", CPUModel: "max", SMBIOSManufacturer: "Nvidia", SMBIOSProduct: "BlueField-3 DPU", SMBIOSSerial: "MT020000010003", NICModel: "virtio-net-pci,romfile=/usr/lib/ipxe/qemu/efi-virtio.rom", Firmware: "/usr/share/OVMF/OVMF.fd", CPUs: 8, MemoryMiB: 4096, AllowEgress: true, Source: SourceStack,
			Environment:   map[string]string{"SHARED": "stack-secret", "TOKEN": "guest-secret"},
			ProbeOverride: &domain.ProbeOverride{Version: 1, Readiness: overrideReady},
		},
	}
	resolved, err := Resolve(input)
	if err != nil {
		t.Fatal(err)
	}
	if resolved.Image != (ImageIdentity{ID: "image-id", Tag: "demo/base", Hash: "sha256:image"}) {
		t.Fatalf("image identity = %#v", resolved.Image)
	}
	if resolved.Arch != "x86_64" || resolved.CPUs != 8 || resolved.MemoryMiB != 4096 ||
		resolved.MachineType != "" || resolved.CPUModel != "max" || resolved.SMBIOSManufacturer != "Nvidia" || resolved.SMBIOSProduct != "BlueField-3 DPU" || resolved.SMBIOSSerial != "MT020000010003" || resolved.NICModel != "virtio-net-pci,romfile=/usr/lib/ipxe/qemu/efi-virtio.rom" || resolved.Firmware != "/usr/share/OVMF/OVMF.fd" {
		t.Fatalf("hardware = %#v", resolved)
	}
	if !resolved.AllowEgress || !resolved.BootOnceNetwork || resolved.SSHUser != "image-user" || resolved.VsockCID != 42 {
		t.Fatalf("runtime defaults = %#v", resolved)
	}
	if resolved.Environment["SHARED"] != "stack-secret" || resolved.Environment["TOKEN"] != "guest-secret" {
		t.Fatalf("environment = %#v", resolved.Environment)
	}
	if resolved.Probes == nil || resolved.Probes.Readiness == nil || resolved.Probes.Readiness.Provider != "http" {
		t.Fatalf("probes = %#v", resolved.Probes)
	}
	wantSources := map[Field]Source{
		FieldImage: SourceStack, FieldArch: SourceStack,
		FieldSMBIOSManufacturer: SourceStack, FieldSMBIOSProduct: SourceStack, FieldSMBIOSSerial: SourceStack, FieldNICModel: SourceStack, FieldFirmware: SourceStack,
		FieldCPUs: SourceStack, FieldMemory: SourceStack, FieldMachineType: SourcePlatform, FieldCPUModel: SourceStack,
		FieldAllowEgress: SourceStack, FieldProbes: SourceStack,
	}
	for field, want := range wantSources {
		if got := resolved.Provenance.Fields[field]; got != want {
			t.Fatalf("source for %q = %q, want %q", field, got, want)
		}
	}
	if resolved.Provenance.Environment["SHARED"] != SourceStack {
		t.Fatalf("environment sources = %#v", resolved.Provenance.Environment)
	}
	provenance := fmt.Sprintf("%#v", resolved.Provenance)
	if strings.Contains(provenance, "stack-secret") || strings.Contains(provenance, "guest-secret") {
		t.Fatalf("provenance retained environment values: %s", provenance)
	}
}

func TestResolveRetainsImageResources(t *testing.T) {
	resolved, err := Resolve(Input{
		ID: "machine-id", Name: "node", Source: SourceCommand,
		Image: &domain.Image{ID: "image-id", Tag: "base", Arch: "x86_64", CPUModel: "qemu64", CPUs: 2, MemoryMiB: 1024},
		NICs:  []domain.MachineNIC{{NetworkName: "default"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if resolved.CPUModel != "qemu64" || resolved.CPUs != 2 || resolved.MemoryMiB != 1024 || resolved.MaxNICSlots != domain.DefaultMaxNICSlots || resolved.Provenance.Fields[FieldCPUModel] != SourceImage || resolved.Provenance.Fields[FieldCPUs] != SourceImage || resolved.Provenance.Fields[FieldMemory] != SourceImage {
		t.Fatalf("resolved resources/sources = %d/%d %#v", resolved.CPUs, resolved.MemoryMiB, resolved.Provenance.Fields)
	}
	if resolved.NICs[0].AttachmentID != "default" || resolved.NICs[0].Slot != 0 {
		t.Fatalf("canonical NIC = %#v", resolved.NICs[0])
	}
}

func TestResolveUsesHostArchitectureAndNormalizesOverrides(t *testing.T) {
	resolved, err := Resolve(Input{ID: "machine-id", Name: "native", HostArchitecture: "arm64"})
	if err != nil {
		t.Fatal(err)
	}
	if resolved.Arch != "aarch64" || resolved.Provenance.Fields[FieldArch] != SourcePlatform {
		t.Fatalf("host architecture/source = %q/%q", resolved.Arch, resolved.Provenance.Fields[FieldArch])
	}

	resolved, err = Resolve(Input{
		ID: "machine-id", Name: "emulated", HostArchitecture: "arm64", Source: SourceCommand,
		Overrides: Overrides{Arch: "x86", Source: SourceCommand},
	})
	if err != nil {
		t.Fatal(err)
	}
	if resolved.Arch != "x86_64" || resolved.Provenance.Fields[FieldArch] != SourceCommand {
		t.Fatalf("override architecture/source = %q/%q", resolved.Arch, resolved.Provenance.Fields[FieldArch])
	}
}

func TestResolveRejectsImageArchitectureMismatch(t *testing.T) {
	_, err := Resolve(Input{
		ID: "machine-id", Name: "node", HostArchitecture: "amd64",
		Image: &domain.Image{Tag: "arm/base", Arch: "aarch64", CPUs: 1, MemoryMiB: 512},
	})
	want := "machine architecture does not match its image\n" +
		"  machine: node\n" +
		"  selected architecture: x86_64\n" +
		"  image: arm/base\n" +
		"  image architecture: aarch64\n" +
		"  hint: select aarch64 for this machine or use an image built for x86_64"
	if err == nil || err.Error() != want {
		t.Fatalf("Resolve error = %q, want %q", err, want)
	}
}

func TestResolveRejectsUnsupportedArchitectureExactly(t *testing.T) {
	_, err := Resolve(Input{ID: "machine-id", Name: "node", HostArchitecture: "amd64", Overrides: Overrides{Arch: "mips"}})
	want := "machine architecture is not supported\n" +
		"  machine: node\n" +
		"  received architecture: mips\n" +
		"  supported architectures: host, x86_64, aarch64\n" +
		"  system error: unsupported machine architecture: mips"
	if err == nil || err.Error() != want {
		t.Fatalf("Resolve error = %q, want %q", err, want)
	}
}

func TestResolveRejectsSMBIOSOptionInjection(t *testing.T) {
	_, err := Resolve(Input{
		ID: "machine-id", Name: "node",
		Overrides: Overrides{SMBIOSProduct: "BlueField-3 DPU,serial=forged"},
	})
	want := "SMBIOS product is invalid\n" +
		"  machine: node\n" +
		"  received product: BlueField-3 DPU,serial=forged\n" +
		"  hint: use a single SMBIOS product string without commas or newlines"
	if err == nil || err.Error() != want {
		t.Fatalf("Resolve error = %q, want %q", err, want)
	}
}

func TestResolveRejectsSMBIOSManufacturerOptionInjection(t *testing.T) {
	_, err := Resolve(Input{
		ID: "machine-id", Name: "node",
		Overrides: Overrides{SMBIOSManufacturer: "Nvidia,product=forged"},
	})
	want := "SMBIOS manufacturer is invalid\n" +
		"  machine: node\n" +
		"  received manufacturer: Nvidia,product=forged\n" +
		"  hint: use a single SMBIOS manufacturer string without commas or newlines"
	if err == nil || err.Error() != want {
		t.Fatalf("Resolve error = %q, want %q", err, want)
	}
}

func TestResolveRejectsSMBIOSSerialOptionInjection(t *testing.T) {
	_, err := Resolve(Input{
		ID: "machine-id", Name: "node",
		Overrides: Overrides{SMBIOSSerial: "MT020000010003,uuid=forged"},
	})
	want := "SMBIOS serial is invalid\n" +
		"  machine: node\n" +
		"  received serial: MT020000010003,uuid=forged\n" +
		"  hint: use a single SMBIOS serial string without commas or newlines"
	if err == nil || err.Error() != want {
		t.Fatalf("Resolve error = %q, want %q", err, want)
	}
}

func TestResolveValidatesAndOverridesManagedNICCapacity(t *testing.T) {
	resolved, err := Resolve(Input{
		ID: "machine-id", Name: "node", NICs: []domain.MachineNIC{{NetworkID: "lab-id", NetworkName: "lab"}},
		Overrides: Overrides{MaxNICSlots: 12, Source: SourceCommand},
	})
	if err != nil {
		t.Fatal(err)
	}
	if resolved.MaxNICSlots != 12 || resolved.Provenance.Fields[FieldMaxNICSlots] != SourceCommand {
		t.Fatalf("max NIC slots/source = %d/%q", resolved.MaxNICSlots, resolved.Provenance.Fields[FieldMaxNICSlots])
	}
	_, err = Resolve(Input{
		ID: "machine-id", Name: "node",
		NICs:      []domain.MachineNIC{{NetworkName: "admin"}, {NetworkName: "data"}},
		Overrides: Overrides{MaxNICSlots: 1},
	})
	want := "managed NIC slot capacity is invalid\n" +
		"  machine: node\n" +
		"  resolved max NIC slots: 1\n" +
		"  declared managed NICs: 2\n" +
		"  supported range: 1 through 33, and at least the declared NIC count"
	if err == nil || err.Error() != want {
		t.Fatalf("Resolve error = %q, want %q", err, want)
	}
	_, err = Resolve(Input{ID: "machine-id", Name: "node", Overrides: Overrides{MaxNICSlotsSet: true}})
	if err == nil || !strings.Contains(err.Error(), "resolved max NIC slots: 0") {
		t.Fatalf("explicit zero MaxNICSlots error = %v", err)
	}
}

func TestResolveReportsCurrentCrossFieldDiagnostics(t *testing.T) {
	tests := []struct {
		name  string
		input Input
		want  string
		cause error
	}{
		{
			name:  "resources",
			input: Input{ID: "id", Name: "node", Image: &domain.Image{Tag: "base", CPUs: 0, MemoryMiB: 512}, NICs: []domain.MachineNIC{{NetworkName: "default"}}},
			want:  "machine resources are invalid\n  machine: node\n  resolved CPUs: 0\n  resolved memory: 512 MiB\n  expected: CPUs and memory greater than zero\n  system error: invalid machine resources",
			cause: ErrInvalidResources,
		},
		{
			name:  "publishing without egress",
			input: Input{ID: "id", Name: "node", Image: &domain.Image{Tag: "base", CPUs: 1, MemoryMiB: 512}, NICs: []domain.MachineNIC{{NetworkName: "default"}}, Publications: []domain.PortPublication{{HostPort: 8080}}},
			want:  "port publishing requires an egress NIC\n  machine: node\n  hint: add '--allow-egress' when creating or running the machine",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := Resolve(test.input)
			if err == nil || err.Error() != test.want {
				t.Fatalf("Resolve error = %q, want %q", err, test.want)
			}
			if test.cause != nil && !errors.Is(err, test.cause) {
				t.Fatalf("Resolve error = %v, want cause %v", err, test.cause)
			}
			if test.name == "resources" && !diagnostic.IsCode(err, diagnostic.CodeCorrupt) {
				t.Fatalf("Resolve error code = %v, want corrupt image metadata", err)
			}
		})
	}
}

func TestResolveCopiesMutableInputs(t *testing.T) {
	probe := &domain.ProbeSpec{Provider: "ssh", Command: []string{"true"}, SuccessStatuses: []int{200}}
	input := Input{
		ID: "id", Name: "node",
		Image: &domain.Image{Tag: "base", CPUs: 1, MemoryMiB: 512, Probes: &domain.ProbeRegistration{Version: 1, Readiness: probe}},
		NICs:  []domain.MachineNIC{{NetworkName: "default", MAC: "02:00:00:00:00:01"}},
		Overrides: Overrides{
			Environment: map[string]string{"TOKEN": "override"},
		},
	}
	resolved, err := Resolve(input)
	if err != nil {
		t.Fatal(err)
	}
	resolved.NICs[0].MAC = "changed"
	resolved.Environment["TOKEN"] = "changed"
	resolved.ImageProbes.Readiness.Command[0] = "changed"
	if input.NICs[0].MAC == "changed" || input.Overrides.Environment["TOKEN"] == "changed" ||
		input.Image.Probes.Readiness.Command[0] == "changed" {
		t.Fatal("resolved specification aliases mutable input")
	}
	if reflect.DeepEqual(resolved.NICs, input.NICs) {
		t.Fatal("mutation did not exercise copied NIC storage")
	}
}

func TestResolveMachineTypeOverride(t *testing.T) {
	for _, machineType := range []string{"", "virt,virtualization=on"} {
		input := Input{ID: "id", Name: "nested", HostArchitecture: "aarch64", Source: SourceStack,
			Overrides: Overrides{MachineType: machineType, Source: SourceStack}}
		resolved, err := Resolve(input)
		if err != nil {
			t.Fatal(err)
		}
		if resolved.MachineType != machineType {
			t.Fatalf("machine type = %q, want %q", resolved.MachineType, machineType)
		}
		wantSource := SourcePlatform
		if machineType != "" {
			wantSource = SourceStack
		}
		if resolved.Provenance.Fields[FieldMachineType] != wantSource {
			t.Fatal("incorrect machine type provenance")
		}
	}
}

func TestResolveHugeTLBBacking(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		spec, err := Resolve(Input{Name: "node", Overrides: Overrides{HugetlbBacked: enabled, Source: SourceStack}})
		if err != nil {
			t.Fatal(err)
		}
		if spec.HugetlbBacked != enabled {
			t.Fatalf("HugeTLB=%t want=%t", spec.HugetlbBacked, enabled)
		}
		machine := domain.Machine{HugetlbBacked: !enabled}
		spec = ResolvedMachineSpec{HugetlbBacked: enabled}
		if got := MachineDifferences(spec, machine); len(got) == 0 || !reflect.DeepEqual(got, []Field{FieldHugetlbBacked}) {
			t.Fatalf("differences=%v", got)
		}
	}
}

func TestResolveSwitchPortCapacity(t *testing.T) {
	nics := make([]domain.MachineNIC, 33)
	for i := range nics {
		nics[i].NetworkName = fmt.Sprintf("port-%d", i)
	}
	resolved, err := Resolve(Input{ID: "switch", Name: "switch", NICs: nics, Overrides: Overrides{MaxNICSlots: 33}})
	if err != nil {
		t.Fatal(err)
	}
	if resolved.MaxNICSlots != 33 || len(resolved.NICs) != 33 {
		t.Fatalf("unexpected capacity: %+v", resolved)
	}
	_, err = Resolve(Input{ID: "switch", Name: "switch", Overrides: Overrides{MaxNICSlots: 34}})
	if err == nil {
		t.Fatal("accepted capacity above 33")
	}
}

func TestResolveNetbootMode(t *testing.T) {
	for _, setting := range []string{"", domain.NetbootModeHTTP} {
		spec, err := Resolve(Input{Name: "dpu", Overrides: Overrides{NetbootMode: setting, Source: SourceStack}})
		if err != nil {
			t.Fatal(err)
		}
		if spec.NetbootMode != setting {
			t.Fatalf("netboot mode=%q want=%q", spec.NetbootMode, setting)
		}
		wantSource := SourcePlatform
		if setting != "" {
			wantSource = SourceStack
		}
		if got := spec.Provenance.Fields[FieldNetbootMode]; got != wantSource {
			t.Fatalf("setting=%q provenance=%s want=%s", setting, got, wantSource)
		}
		machine := domain.Machine{NetbootMode: domain.NetbootModeHTTP}
		if setting == domain.NetbootModeHTTP {
			machine.NetbootMode = ""
		}
		spec = ResolvedMachineSpec{NetbootMode: setting}
		if got := MachineDifferences(spec, machine); !reflect.DeepEqual(got, []Field{FieldNetbootMode}) {
			t.Fatalf("differences=%v", got)
		}
	}
	// "any" is the firmware default: it resolves to unset, from the platform, and
	// shows no drift against a machine created without the field.
	spec, err := Resolve(Input{Name: "dpu", Overrides: Overrides{NetbootMode: domain.NetbootModeAny, Source: SourceStack}})
	if err != nil {
		t.Fatal(err)
	}
	if spec.NetbootMode != "" || spec.Provenance.Fields[FieldNetbootMode] != SourcePlatform {
		t.Fatalf("any resolved to %q from %s", spec.NetbootMode, spec.Provenance.Fields[FieldNetbootMode])
	}
	for _, field := range MachineDifferences(spec, domain.Machine{}) {
		if field == FieldNetbootMode {
			t.Fatal("any drifted from a machine without a netboot mode")
		}
	}
}

func TestResolveTPM(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		spec, err := Resolve(Input{Name: "node", Overrides: Overrides{TPM: enabled, Source: SourceStack}})
		if err != nil {
			t.Fatal(err)
		}
		if spec.TPM != enabled {
			t.Fatalf("TPM=%t want=%t", spec.TPM, enabled)
		}
		machine := domain.Machine{TPM: !enabled}
		spec = ResolvedMachineSpec{TPM: enabled}
		if got := MachineDifferences(spec, machine); !reflect.DeepEqual(got, []Field{FieldTPM}) {
			t.Fatalf("differences=%v", got)
		}
	}
}
