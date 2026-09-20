// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package native

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/nvidia-dev/vmctl/internal/devicecore"
	"github.com/nvidia-dev/vmctl/internal/devicecore/transport"
	"github.com/nvidia-dev/vmctl/pkg/device"
)

func TestDMAAndFilesystemCapabilitiesShareAttachmentLifetime(t *testing.T) {
	t.Cleanup(resetRegistration)
	var memory device.Memory
	var filesystem device.FileSystem
	if err := Register(func(_ string, host device.Host, _ device.Peers, vmd device.VMD) (device.Model, error) {
		var err error
		memory, err = host.Memory()
		if err != nil {
			return nil, err
		}
		filesystem, err = vmd.FS()
		if err != nil {
			return nil, err
		}
		return &emptyModel{}, nil
	}); err != nil {
		t.Fatal(err)
	}
	directory := t.TempDir()
	if err := os.Chmod(directory, 0700); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(devicecore.Configuration{
		Configuration: transport.Configuration{Port: "test"}, Filesystem: directory,
	})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "launch.json")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	instance, err := openDMA(path, &testDMA{})
	if err != nil {
		t.Fatal(err)
	}
	file, err := filesystem.OpenFile("firmware", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.Write([]byte("saved")); err != nil {
		t.Fatal(err)
	}
	if err := instance.Close(); err != nil {
		t.Fatal(err)
	}
	if err := memory.Read(0, nil); !errors.Is(err, ErrDMAUnavailable) {
		t.Fatalf("closed DMA: %v", err)
	}
	if _, err := file.Write([]byte("late")); !errors.Is(err, fs.ErrClosed) {
		t.Fatalf("closed filesystem handle: %v", err)
	}
}

type testDMA struct{ calls int }

func (d *testDMA) Read(uint64, []byte) error  { d.calls++; return nil }
func (d *testDMA) Write(uint64, []byte) error { d.calls++; return nil }

func TestDMALimitsAndClosedLifetime(t *testing.T) {
	backend := &testDMA{}
	memory := &dmaAccess{backend: backend}
	for _, transfer := range []func(uint64, []byte) error{memory.Read, memory.Write} {
		for _, request := range []struct {
			address uint64
			data    []byte
		}{
			{^uint64(0), make([]byte, 2)}, {0, make([]byte, device.MaxDMATransfer+1)},
		} {
			if err := transfer(request.address, request.data); err == nil || err.Error() != "device DMA transfer exceeds its size or address limit" {
				t.Fatalf("invalid transfer: %v", err)
			}
		}
		for _, request := range []struct {
			address uint64
			data    []byte
		}{
			{^uint64(0), []byte{1}}, {0, make([]byte, device.MaxDMATransfer)}, {^uint64(0), nil},
		} {
			if err := transfer(request.address, request.data); err != nil {
				t.Fatal(err)
			}
		}
	}
	if backend.calls != 6 {
		t.Fatalf("invalid requests reached backend: %d", backend.calls)
	}
	memory.closed.Store(true)
	for _, transfer := range []func(uint64, []byte) error{memory.Read, memory.Write} {
		if err := transfer(0, nil); !errors.Is(err, ErrDMAUnavailable) || err.Error() != "native device cannot access guest memory\n  system error: guest DMA is unavailable outside a live frontend callback" {
			t.Fatalf("closed DMA: %v", err)
		}
	}
	if backend.calls != 6 {
		t.Fatal("closed access reached frontend")
	}
}

func TestDMAFaultPreservesFrontendResult(t *testing.T) {
	err := dmaError(&DMAFault{Status: 8})
	var fault *DMAFault
	if !errors.Is(err, ErrDMATransfer) || !errors.As(err, &fault) || fault.Status != 8 || err.Error() != "native device cannot access guest memory\n  system error: PCI DMA transaction failed (frontend status 8)" {
		t.Fatalf("DMA result lost: %v", err)
	}
}

func TestDMAFactoryCapabilityAndRevocation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "launch.json")
	if err := os.WriteFile(path, []byte(`{"port":"test","peers":[]}`), 0600); err != nil {
		t.Fatal(err)
	}
	for _, failure := range []bool{false, true} {
		t.Run(map[bool]string{false: "close", true: "factory failure"}[failure], func(t *testing.T) {
			t.Cleanup(resetRegistration)
			var retained device.Memory
			var retainedHost device.Host
			cause := errors.New("factory failed")
			if err := Register(func(port string, host device.Host, peers device.Peers, _ device.VMD) (device.Model, error) {
				if port != "test" || len(peers.List()) != 0 {
					t.Fatal("factory lost port or membership")
				}
				memory, err := host.Memory()
				if err != nil {
					return nil, err
				}
				retained, retainedHost = memory, host
				again, err := host.Memory()
				if err != nil {
					return nil, err
				}
				if again != memory {
					t.Fatal("Memory returned another capability")
				}
				if failure {
					return nil, cause
				}
				return &emptyModel{}, nil
			}); err != nil {
				t.Fatal(err)
			}
			backend := &testDMA{}
			i, err := openDMA(path, backend)
			if failure {
				if !errors.Is(err, cause) {
					t.Fatalf("factory error lost: %v", err)
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				if err := i.Close(); err != nil {
					t.Fatal(err)
				}
			}
			if retained == nil {
				t.Fatal("DMA capability missing")
			}
			if memory, err := retainedHost.Memory(); memory != nil || !errors.Is(err, ErrDMAUnavailable) {
				t.Fatalf("retained host allowed memory acquisition: %v", err)
			}
			if err := retained.Read(0, []byte{0}); !errors.Is(err, ErrDMAUnavailable) {
				t.Fatalf("retained capability was not revoked: %v", err)
			}
			if backend.calls != 0 {
				t.Fatal("revoked DMA reached frontend")
			}
		})
	}
	t.Cleanup(resetRegistration)
	if err := Register(func(_ string, host device.Host, _ device.Peers, _ device.VMD) (device.Model, error) {
		memory, err := host.Memory()
		if memory != nil || !errors.Is(err, ErrDMADisabled) || err.Error() != "native device cannot access guest memory\n  hint: declare DMA for this port in device.json and use a frontend with DMA support" {
			t.Fatalf("undeclared DMA capability: memory=%v error=%v", memory, err)
		}
		return &emptyModel{}, nil
	}); err != nil {
		t.Fatal(err)
	}
	i, err := open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := i.Close(); err != nil {
		t.Fatal(err)
	}
}

type emptyModel struct{}

func (*emptyModel) Read(uint32, uint64, uint32) uint64   { return 0 }
func (*emptyModel) Write(uint32, uint64, uint64, uint32) {}
func (*emptyModel) Reset()                               {}
func (*emptyModel) IRQ() bool                            { return false }
