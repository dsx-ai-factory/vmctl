// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package devicetest supplies in-memory, non-executable ELF fixtures for package tests.
package devicetest

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"runtime"
	"testing"

	"github.com/nvidia-dev/vmctl/internal/clients/godevice"
	"github.com/nvidia-dev/vmctl/internal/deviceartifact"
	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/pkg/device"
)

func Bundle(architecture string) (deviceartifact.Bundle, error) {
	library := make([]byte, 64)
	copy(library, []byte{0x7f, 'E', 'L', 'F', 2, 1, 1})
	binary.LittleEndian.PutUint16(library[16:], 3)
	machine, variant := uint16(62), "v1"
	if architecture == "arm64" {
		machine, variant = 183, "v8"
	}
	binary.LittleEndian.PutUint16(library[18:], machine)
	binary.LittleEndian.PutUint32(library[20:], 1)
	binary.LittleEndian.PutUint16(library[52:], 64)
	metadata := deviceartifact.Metadata{
		Schema: deviceartifact.Schema, Name: "simple", Version: "1.0.0",
		Platform:           deviceartifact.Platform{OS: "linux", Architecture: architecture, Variant: variant},
		Runtime:            deviceartifact.Runtime{NativeABI: 2, Frontend: "vmctl-pci-v2", QEMU: []string{"9.2.4"}},
		Libc:               deviceartifact.Libc{Name: "glibc", MinimumVersion: "2.35"},
		GuestArchitectures: []string{"x86_64"}, GuestMachines: []string{"q35"},
		Device:  domain.DeviceDescriptor{ABI: 2, Name: "simple", Ports: Ports("left", "right")},
		Library: deviceartifact.Library{Digest: deviceartifact.Digest(library), Size: int64(len(library))},
	}
	config, err := deviceartifact.Encode(metadata)
	return deviceartifact.Bundle{Metadata: metadata, Library: library, Config: config}, err
}

// Ports supplies a fresh one-BAR interface for each named fixture port.
func Ports(names ...string) map[string]device.PCIInterface {
	ports := make(map[string]device.PCIInterface, len(names))
	for _, name := range names {
		ports[name] = device.PCIInterface{PCI: device.PCIIdentity{VendorID: 4660, DeviceID: 4592, ClassID: 0x0880, Revision: 0xff}, BARs: []uint64{4096}}
	}
	return ports
}

// Compiler stands in for the Go toolchain. Build writes a host-architecture
// ELF fixture whose trailing byte is Revision; Describe returns Descriptor.
type Compiler struct {
	Descriptor domain.DeviceDescriptor
	Revision   byte
	Builds     int
	// DuringBuild runs while compiling, for example to change inputs.
	DuringBuild func()
}

func (c *Compiler) Build(_ context.Context, _ string, output string) error {
	c.Builds++
	if c.DuringBuild != nil {
		c.DuringBuild()
	}
	b, err := Bundle(runtime.GOARCH)
	if err != nil {
		return err
	}
	return os.WriteFile(output, append(b.Library, c.Revision), 0600)
}

func (c *Compiler) Describe(context.Context, string) ([]byte, error) {
	return json.Marshal(c.Descriptor)
}

// Inputs reports the fixture's source state as toolchain settings, so any
// change to Revision or Descriptor changes the build input hash.
func (c *Compiler) Inputs(context.Context, string) (godevice.Inputs, error) {
	descriptor, err := json.Marshal(c.Descriptor)
	if err != nil {
		return godevice.Inputs{}, err
	}
	return godevice.Inputs{Environment: map[string]string{"fixture-revision": fmt.Sprint(c.Revision), "fixture-descriptor": string(descriptor)}}, nil
}

// NewCompiler describes the simple fixture device with the named ports.
func NewCompiler(ports ...string) *Compiler {
	if len(ports) == 0 {
		ports = []string{"left", "right"}
	}
	d := Simple()
	d.Ports = Ports(ports...)
	return &Compiler{Descriptor: d}
}

// Sources routes each device source directory to its own fake compiler.
type Sources map[string]*Compiler

func (s Sources) compiler(source string) (*Compiler, error) {
	if c, ok := s[source]; ok {
		return c, nil
	}
	return nil, fmt.Errorf("no fixture compiler for %s", source)
}

func (s Sources) Build(ctx context.Context, source, output string) error {
	c, err := s.compiler(source)
	if err != nil {
		return err
	}
	return c.Build(ctx, source, output)
}

func (s Sources) Inputs(ctx context.Context, source string) (godevice.Inputs, error) {
	c, err := s.compiler(source)
	if err != nil {
		return godevice.Inputs{}, err
	}
	return c.Inputs(ctx, source)
}

func (s Sources) Describe(ctx context.Context, source string) ([]byte, error) {
	c, err := s.compiler(source)
	if err != nil {
		return nil, err
	}
	return c.Describe(ctx, source)
}

// Add creates a source directory whose setup declares descriptor.
func (s Sources) Add(t testing.TB, descriptor domain.DeviceDescriptor) (string, *Compiler) {
	t.Helper()
	source := t.TempDir()
	s[source] = &Compiler{Descriptor: descriptor}
	return source, s[source]
}

// Simple describes the two-port simple fixture device.
func Simple() domain.DeviceDescriptor {
	return domain.DeviceDescriptor{ABI: 2, Name: "simple", Ports: Ports("left", "right")}
}
