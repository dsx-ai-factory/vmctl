// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package machinespec

import "github.com/nvidia-dev/vmctl/internal/domain"

type Source string

const (
	SourcePlatform Source = "platform"
	SourceImage    Source = "image"
	SourceStack    Source = "stack"
	SourceCommand  Source = "command"
)

type Field string

const (
	FieldIdentity           Field = "identity"
	FieldStack              Field = "stack"
	FieldImage              Field = "image"
	FieldArch               Field = "architecture"
	FieldMachineType        Field = "machine-type"
	FieldCPUModel           Field = "cpu-model"
	FieldSMBIOSManufacturer Field = "smbios-manufacturer"
	FieldSMBIOSProduct      Field = "smbios-product"
	FieldSMBIOSSerial       Field = "smbios-serial"
	FieldCPUs               Field = "cpus"
	FieldMemory             Field = "memory"
	FieldHugetlbBacked      Field = "hugetlb-backed"
	FieldTPM                Field = "tpm"
	FieldMaxNICSlots        Field = "max-nic-slots"
	FieldNICModel           Field = "nic-model"
	FieldFirmware           Field = "firmware"
	FieldNetbootProtocols   Field = "netboot-protocols"
	FieldNICs               Field = "nics"
	FieldAllowEgress        Field = "allow-egress"
	FieldPublications       Field = "publications"
	FieldEnvironment        Field = "environment"
	FieldBootOnceNetwork    Field = "boot-once-network"
	FieldVsockCID           Field = "vsock-cid"
	FieldSSHUser            Field = "ssh-user"
	FieldProbes             Field = "probes"
)

type Overrides struct {
	MachineType        string
	Arch               string
	CPUModel           string
	SMBIOSManufacturer string
	SMBIOSProduct      string
	SMBIOSSerial       string
	NICModel           string
	Firmware           string
	NetbootProtocols   []string
	CPUs               int
	HugetlbBacked      bool
	TPM                bool
	MemoryMiB          int
	MaxNICSlots        int
	MaxNICSlotsSet     bool
	AllowEgress        bool
	Environment        map[string]string
	ProbeOverride      *domain.ProbeOverride
	Source             Source
}

type Input struct {
	ID       string
	Name     string
	Stack    string
	Source   Source
	VsockCID uint32
	// HostArchitecture is a Go or canonical architecture name. Adapters set it
	// from the runtime host; empty retains x86_64 for dependency-neutral callers.
	HostArchitecture string

	Image       *domain.Image
	ImageSource Source

	NICs         []domain.MachineNIC
	Publications []domain.PortPublication
	Overrides    Overrides
}

type ImageIdentity struct {
	ID   string
	Tag  string
	Hash string
}

type Provenance struct {
	Fields      map[Field]Source
	Environment map[string]Source
}

type ResolvedMachineSpec struct {
	ID    string
	Name  string
	Stack string

	Image ImageIdentity

	Arch               string
	MachineType        string
	CPUModel           string
	SMBIOSManufacturer string
	SMBIOSProduct      string
	SMBIOSSerial       string
	CPUs               int
	HugetlbBacked      bool
	TPM                bool
	MemoryMiB          int
	MaxNICSlots        int
	NICModel           string
	Firmware           string
	FirmwareImage      string
	FirmwareDigest     string
	NetbootProtocols   []string

	NICs         []domain.MachineNIC
	AllowEgress  bool
	Publications []domain.PortPublication
	Environment  map[string]string

	BootOnceNetwork bool
	VsockCID        uint32
	SSHUser         string
	ImageProbes     *domain.ProbeRegistration
	ProbeOverride   *domain.ProbeOverride
	Probes          *domain.ProbeRegistration

	Provenance Provenance
}
