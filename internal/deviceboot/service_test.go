// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package deviceboot_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nvidia-dev/vmctl/internal/deviceboot"
	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/internal/state"
	"github.com/nvidia-dev/vmctl/pkg/device"
)

func fixture(t *testing.T) (*state.Store, domain.DeviceBootMedia) {
	t.Helper()
	s := state.MustNew(t.TempDir())
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	d := domain.VirtualDevice{ID: "device", Name: "board", Stack: "test", Descriptor: device.Descriptor{ABI: 2, Name: "test", Ports: map[string]device.PCIInterface{"chip": {Chip: true, PowerControl: true}}}, Ports: []domain.DevicePort{{Name: "chip", BindingID: "binding"}}}
	if err := s.AddDevice(t.Context(), d); err != nil {
		t.Fatal(err)
	}
	if err := s.Add(t.Context(), domain.Machine{ID: "target", Name: "target", Stack: "test", State: domain.MachineStopped, Devices: []domain.DeviceAttachment{{Name: "board", DeviceID: d.ID, Source: d.Name, Port: "chip"}}}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetStackDeviceLifecycle(t.Context(), "test", true); err != nil {
		t.Fatal(err)
	}
	devices, err := s.ListDevices(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return s, domain.DeviceBootMedia{TargetID: "target", DeviceBootSelection: domain.DeviceBootSelection{DeviceID: "device", Port: "chip", BindingID: "binding", Epoch: devices[0].LifecycleEpoch}}
}
func content(owner domain.DeviceBootMedia, data []byte) domain.DeviceBootMedia {
	digest := sha256.Sum256(data)
	owner.SHA256 = hex.EncodeToString(digest[:])
	owner.SizeBytes = int64(len(data))
	return owner
}
func TestDeviceBootImportChecksContentOwnershipAndCleanup(t *testing.T) {
	store, owner := fixture(t)
	service := deviceboot.NewService(store)
	data := bytes.Repeat([]byte("boot image"), 10000)
	owner = content(owner, data)
	selection, err := service.Import(t.Context(), owner, bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if err := service.Validate(t.Context(), "target", selection); err != nil {
		t.Fatal(err)
	}
	if err := service.Validate(t.Context(), "other", selection); err == nil {
		t.Fatal("cross-target media was accepted")
	}
	altered := selection
	altered.BindingID = "other"
	if err := service.Validate(t.Context(), "target", altered); err == nil {
		t.Fatal("changed binding was accepted")
	}
	path, err := deviceboot.Path(store.Dir(), selection.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, bytes.Repeat([]byte("x"), len(data)), 0600); err != nil {
		t.Fatal(err)
	}
	if err := service.Validate(t.Context(), "target", selection); err == nil || err.Error() != "selected device boot media checksum changed" {
		t.Fatalf("corruption=%v", err)
	}
	if err := store.SetStackDeviceLifecycle(t.Context(), "test", false); err != nil {
		t.Fatal(err)
	}
	if err := service.Validate(t.Context(), "target", selection); err == nil || !strings.Contains(err.Error(), "authority") {
		t.Fatalf("revocation=%v", err)
	}
	if err := service.DestroyOwnedByMachine(t.Context(), "other"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal("other target removed our media", err)
	}
	if err := service.DestroyOwnedByMachine(t.Context(), "target"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("cleanup=%v", err)
	}
	records, err := store.ListDeviceBootMedia(t.Context())
	if err != nil || len(records) != 0 {
		t.Fatalf("records=%v error=%v", records, err)
	}
}
func TestDeviceBootRejectedUploadsLeaveNoStateOrStorage(t *testing.T) {
	for _, kind := range []string{"truncated", "checksum", "extra", "cancelled", "wrong owner"} {
		t.Run(kind, func(t *testing.T) {
			store, owner := fixture(t)
			service := deviceboot.NewService(store)
			data := []byte("boot image")
			owner = content(owner, data)
			source := data
			ctx := t.Context()
			switch kind {
			case "truncated":
				source = source[:3]
			case "checksum":
				owner.SHA256 = strings.Repeat("a", 64)
			case "extra":
				source = append(source, '!')
			case "cancelled":
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(ctx)
				cancel()
			case "wrong owner":
				owner.TargetID = "other"
			}
			if _, err := service.Import(ctx, owner, bytes.NewReader(source)); err == nil {
				t.Fatal("invalid upload accepted")
			}
			records, err := store.ListDeviceBootMedia(t.Context())
			if err != nil || len(records) != 0 {
				t.Fatalf("records=%v error=%v", records, err)
			}
			files, err := os.ReadDir(filepath.Join(store.Dir(), "device-boot"))
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				t.Fatal(err)
			}
			if len(files) != 0 {
				t.Fatalf("leaked storage: %v", files)
			}
		})
	}
}
func TestDeviceBootRecoveryWaitsForTargetClaim(t *testing.T) {
	store, owner := fixture(t)
	service := deviceboot.NewService(store)
	owner = content(owner, []byte("image"))
	owner.ID = "interrupted"
	owner.Phase = "creating"
	if err := store.AddDeviceBootMedia(t.Context(), owner); err != nil {
		t.Fatal(err)
	}
	release, err := store.ClaimMachineOperation(t.Context(), "target")
	if err != nil {
		t.Fatal(err)
	}
	if err := service.Reconcile(t.Context()); err != nil {
		t.Fatal(err)
	}
	records, err := store.ListDeviceBootMedia(t.Context())
	if err != nil || len(records) != 1 {
		t.Fatalf("active upload was removed: %v %v", records, err)
	}
	if err := release(); err != nil {
		t.Fatal(err)
	}
	if err := service.Reconcile(t.Context()); err != nil {
		t.Fatal(err)
	}
	records, err = store.ListDeviceBootMedia(t.Context())
	if err != nil || len(records) != 0 {
		t.Fatalf("interrupted upload remains: %v %v", records, err)
	}
}
