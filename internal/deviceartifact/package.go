// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package deviceartifact defines the versioned, compiler-independent device package.
package deviceartifact

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"debug/elf"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/pkg/device"
)

const (
	Schema          = "vm.device/registry/v1"
	ArtifactType    = "application/vnd.vmctl.device.v1"
	ConfigMediaType = "application/vnd.vmctl.device.config.v1+json"
	LayerMediaType  = "application/vnd.vmctl.device.layer.v1.tar+gzip"
	MaxConfigSize   = 64 << 10
	MaxLibrarySize  = 64 << 20
	MaxLayerSize    = MaxLibrarySize + (1 << 20)
)

type Platform struct {
	OS           string `json:"os"`
	Architecture string `json:"architecture"`
	Variant      string `json:"variant"`
}

type Runtime struct {
	NativeABI int      `json:"native_abi"`
	Frontend  string   `json:"frontend"`
	QEMU      []string `json:"qemu_versions"`
}

type Libc struct {
	Name           string `json:"name"`
	MinimumVersion string `json:"minimum_version"`
}

type Library struct {
	Digest string `json:"digest"`
	Size   int64  `json:"size"`
}

type Metadata struct {
	Schema             string                  `json:"schema"`
	Name               string                  `json:"name"`
	Version            string                  `json:"version"`
	Platform           Platform                `json:"platform"`
	Runtime            Runtime                 `json:"runtime"`
	Libc               Libc                    `json:"libc"`
	GuestArchitectures []string                `json:"guest_architectures"`
	GuestMachines      []string                `json:"guest_machines"`
	Device             domain.DeviceDescriptor `json:"device"`
	Library            Library                 `json:"library"`
}

// Bundle has verified content and the immutable registry manifest selecting it.
type Bundle struct {
	Metadata Metadata
	Config   []byte
	Manifest []byte
	Library  []byte
	Digest   string
}

type Entry struct {
	Reference   string   `json:"reference,omitempty"`
	Digest      string   `json:"digest"`
	Metadata    Metadata `json:"metadata"`
	LibraryPath string   `json:"-"`
}

var localName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}$`)
var version = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?$`)
var libcVersion = regexp.MustCompile(`^[0-9]+\.[0-9]+(\.[0-9]+)?$`)

func ValidName(name string) bool { return localName.MatchString(name) }

func Invalid(summary string, cause error) error {
	return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: summary, Cause: cause}
}

func ValidateDescriptor(d domain.DeviceDescriptor) error {
	if d.ABI != 2 || !ValidName(d.Name) || len(d.Ports) < 2 || len(d.Ports) > 3 {
		return Invalid("device manifest requires ABI 2 and two or three named PCI ports", nil)
	}
	for _, port := range d.PortNames() {
		if !ValidName(port) {
			return Invalid("device manifest requires ABI 2 and two or three named PCI ports", nil)
		}
		if err := ValidatePort(d.Ports[port]); err != nil {
			return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "device port interface is invalid", Fields: []diagnostic.Field{{Label: "port", Value: port}}, Cause: err}
		}
	}
	return nil
}

// ValidatePort accepts either a PCI function or a daemon-owned chip endpoint.
func ValidatePort(p device.PCIInterface) error {
	if !p.Chip {
		return ValidatePCIInterface(p)
	}
	if p.PCI != (device.PCIIdentity{}) || len(p.BARs) != 0 || p.DMA || p.NoINTx || p.MSIXVectors != 0 || p.DeferredReady || p.SRIOV != nil || p.PCIVendorBytes != 0 || p.PCIVPDBytes != 0 {
		return Invalid("chip power port cannot declare a PCI interface", nil)
	}
	return nil
}

func ValidatePCIInterface(p device.PCIInterface) error {
	if p.Chip {
		return Invalid("chip power port has no PCI frontend", nil)
	}
	if p.PCI.VendorID == 0 || p.PCI.DeviceID == 0 || len(p.BARs) == 0 || len(p.BARs) > 6 {
		return Invalid("device PCI interface requires nonzero vendor/device IDs and one to six memory BARs", nil)
	}
	if p.MSIXVectors > 64 || (p.MSIXVectors != 0 && (!p.NoINTx || len(p.BARs) > 5)) {
		return Invalid("device MSI-X requires 1 to 64 vectors, no INTx and BAR5 reserved for its table", nil)
	}
	if n := p.PCIVendorBytes; n != 0 && (n < 4 || n > 32 || n%4 != 0) {
		return Invalid("device PCI vendor capability requires 4 to 32 bytes in whole dwords", nil)
	}
	if n := p.PCIVPDBytes; n != 0 && (n < 4 || n > 32768 || n%4 != 0) {
		return Invalid("device PCI VPD requires 4 bytes to 32 KiB in whole dwords", nil)
	}
	if v := p.SRIOV; v != nil && (v.TotalVFs == 0 || v.TotalVFs > 255 || v.DeviceID == 0 || !p.DMA || p.MSIXVectors == 0) {
		return Invalid("device SR-IOV requires 1 to 255 VFs, a VF device ID, DMA and MSI-X", nil)
	}
	for _, size := range p.BARs {
		if size < 4096 || size > 1<<30 || size&(size-1) != 0 {
			return Invalid("device memory BAR size must be a power of two from 4 KiB to 1 GiB", nil)
		}
	}
	return nil
}

func (m Metadata) Validate() error {
	if m.Schema != Schema {
		return Invalid("device package schema is unsupported", nil)
	}
	if !ValidName(m.Name) || !version.MatchString(m.Version) || m.Device.Name != m.Name {
		return Invalid("device package requires a device name and release version", nil)
	}
	if m.Platform.OS != "linux" || (m.Platform.Architecture != "amd64" && m.Platform.Architecture != "arm64") {
		return Invalid("device package requires a Linux amd64 or arm64 platform", nil)
	}
	// v1 deliberately supports portable CPU baselines only. Never silently select
	// an artifact that requires CPU features the consumer has not checked.
	if (m.Platform.Architecture == "amd64" && m.Platform.Variant != "v1") || (m.Platform.Architecture == "arm64" && m.Platform.Variant != "v8") {
		return Invalid("device package requires the amd64 v1 or arm64 v8 CPU baseline", nil)
	}
	if m.Runtime.NativeABI != 2 || m.Runtime.Frontend != "vmctl-pci-v2" || len(m.Runtime.QEMU) == 0 {
		return Invalid("device package requires native ABI 2 and the vmctl-pci-v2 frontend", nil)
	}
	for _, v := range m.Runtime.QEMU {
		if !version.MatchString(v) {
			return Invalid("device package QEMU version is invalid", nil)
		}
	}
	if m.Libc.Name != "glibc" || !libcVersion.MatchString(m.Libc.MinimumVersion) {
		return Invalid("device package requires a minimum glibc version", nil)
	}
	if !validGuestPlatforms(m.GuestArchitectures, m.GuestMachines) {
		return Invalid("device package requires x86_64 q35 or aarch64 virt guest platforms without duplicates", nil)
	}
	if err := ValidateDescriptor(m.Device); err != nil {
		return err
	}
	if !ValidDigest(m.Library.Digest) || m.Library.Size <= 0 || m.Library.Size > MaxLibrarySize {
		return Invalid("device package library digest or size is invalid", nil)
	}
	return nil
}

func validGuestPlatforms(architectures, machines []string) bool {
	if len(architectures) == 0 || len(architectures) > 2 || len(machines) != len(architectures) {
		return false
	}
	seen := make(map[string]bool)
	for _, arch := range architectures {
		if seen[arch] || (arch != "x86_64" && arch != "aarch64") {
			return false
		}
		seen[arch] = true
		machine := "q35"
		if arch == "aarch64" {
			machine = "virt"
		}
		if !slices.Contains(machines, machine) {
			return false
		}
	}
	return true
}

func CheckGuest(m Metadata, architecture, machine string) error {
	validPair := (architecture == "x86_64" && machine == "q35") || (architecture == "aarch64" && machine == "virt")
	if !validPair || !slices.Contains(m.GuestArchitectures, architecture) || !slices.Contains(m.GuestMachines, machine) {
		return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "device package is incompatible with this guest", Fields: []diagnostic.Field{{Label: "guest architecture", Value: architecture}, {Label: "guest machine", Value: machine}, {Label: "supported architectures", Value: strings.Join(m.GuestArchitectures, ", ")}, {Label: "supported machines", Value: strings.Join(m.GuestMachines, ", ")}}}
	}
	return nil
}

func Decode(data []byte) (Metadata, error) {
	var m Metadata
	if len(data) == 0 || len(data) > MaxConfigSize {
		return m, Invalid("device package metadata exceeds the supported size", nil)
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(&m); err != nil {
		return m, Invalid("device package metadata is invalid", err)
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return m, Invalid("device package metadata has trailing data", err)
	}
	return m, m.Validate()
}

func Digest(data []byte) string {
	h := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(h[:])
}

func ValidDigest(digest string) bool {
	if len(digest) != 71 || !strings.HasPrefix(digest, "sha256:") {
		return false
	}
	for _, c := range digest[7:] {
		if !strings.ContainsRune("0123456789abcdef", c) {
			return false
		}
	}
	return true
}

func ValidateLibrary(m Metadata, data []byte) error {
	if int64(len(data)) != m.Library.Size || Digest(data) != m.Library.Digest {
		return Invalid("device package library does not match its declared digest and size", nil)
	}
	f, err := elf.NewFile(bytes.NewReader(data))
	if err != nil {
		return Invalid("device package library is not a valid ELF shared library", err)
	}
	// NewFile has no owned file descriptor and therefore needs no Close.
	machine := elf.EM_X86_64
	if m.Platform.Architecture == "arm64" {
		machine = elf.EM_AARCH64
	}
	if f.Type != elf.ET_DYN || f.Class != elf.ELFCLASS64 || f.Data != elf.ELFDATA2LSB || f.Machine != machine {
		return Invalid("device package library does not match its host platform", nil)
	}
	return nil
}

func CheckHost(m Metadata, os, architecture string) error {
	if m.Platform.OS != os || m.Platform.Architecture != architecture {
		return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "device package is incompatible with this host", Fields: []diagnostic.Field{{Label: "package platform", Value: m.Platform.OS + "/" + m.Platform.Architecture}, {Label: "host platform", Value: os + "/" + architecture}}}
	}
	return nil
}

func CompatibleRelease(a, b Metadata) bool {
	// Platform-specific libc and library digests may differ across variants.
	return a.Name == b.Name && a.Version == b.Version && a.Runtime.Frontend == b.Runtime.Frontend && a.Runtime.NativeABI == b.Runtime.NativeABI && slices.Equal(a.Runtime.QEMU, b.Runtime.QEMU) && slices.Equal(a.GuestArchitectures, b.GuestArchitectures) && slices.Equal(a.GuestMachines, b.GuestMachines) && a.Device.ABI == b.Device.ABI && a.Device.Name == b.Device.Name && a.Device.Filesystem == b.Device.Filesystem && maps.EqualFunc(a.Device.Ports, b.Device.Ports, func(a, b device.PCIInterface) bool {
		return a.Chip == b.Chip && a.PCI == b.PCI && slices.Equal(a.BARs, b.BARs) && a.DMA == b.DMA && a.Events == b.Events && a.NoINTx == b.NoINTx && a.MSIXVectors == b.MSIXVectors && a.DeferredReady == b.DeferredReady && sameSRIOV(a.SRIOV, b.SRIOV) && a.PCIVendorBytes == b.PCIVendorBytes && a.PCIVPDBytes == b.PCIVPDBytes
	})
}

func EncodeLayer(data []byte) ([]byte, error) {
	var out bytes.Buffer
	gz := gzip.NewWriter(&out)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: "device.so", Mode: 0600, Size: int64(len(data))}); err != nil {
		return nil, errors.Join(err, tw.Close(), gz.Close())
	}
	if _, err := tw.Write(data); err != nil {
		return nil, errors.Join(err, tw.Close(), gz.Close())
	}
	if err := errors.Join(tw.Close(), gz.Close()); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func DecodeLayer(m Metadata, data []byte) (_ []byte, returnErr error) {
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, Invalid("device package layer is not gzip data", err)
	}
	defer func() { returnErr = errors.Join(returnErr, gz.Close()) }()
	tr := tar.NewReader(io.LimitReader(gz, MaxLibrarySize+(1<<20)))
	h, err := tr.Next()
	if err != nil {
		return nil, Invalid("device package library entry is missing", err)
	}
	if h.Name != "device.so" || h.Typeflag != tar.TypeReg || h.Size != m.Library.Size {
		return nil, Invalid("device package layer must contain one regular device.so file", nil)
	}
	library, err := io.ReadAll(io.LimitReader(tr, MaxLibrarySize+1))
	if err != nil {
		return nil, Invalid("device package library cannot be read", err)
	}
	if _, err := tr.Next(); err != io.EOF {
		return nil, Invalid("device package layer contains additional entries or invalid trailing data", err)
	}
	// Force gzip footer verification without permitting an unbounded trailer.
	if tail, err := io.ReadAll(io.LimitReader(gz, 1<<20)); err != nil {
		return nil, Invalid("device package layer checksum is invalid", err)
	} else if len(tail) != 0 {
		return nil, Invalid("device package layer has trailing data", nil)
	}
	if err := ValidateLibrary(m, library); err != nil {
		return nil, err
	}
	return library, nil
}

func Encode(m Metadata) ([]byte, error) {
	if err := m.Validate(); err != nil {
		return nil, err
	}
	b, err := json.Marshal(m)
	if err != nil {
		return nil, Invalid("device package metadata cannot be encoded", err)
	}
	if len(b) > MaxConfigSize {
		return nil, Invalid("device package metadata exceeds the supported size", fmt.Errorf("maximum %d bytes", MaxConfigSize))
	}
	return b, nil
}

func sameSRIOV(a, b *device.SRIOV) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}
