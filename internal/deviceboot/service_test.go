// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package deviceboot_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nvidia-dev/vmctl/internal/deviceboot"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/internal/identifier"
	vmmedia "github.com/nvidia-dev/vmctl/internal/media"
	"github.com/nvidia-dev/vmctl/internal/state"
	vmvolume "github.com/nvidia-dev/vmctl/internal/volume"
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

func TestDeviceBootUsesSharedVolumeStorage(t *testing.T) {
	store, owner := fixture(t)
	data := []byte("shared boot image")
	selection, err := deviceboot.NewService(store).Import(t.Context(), content(owner, data), bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	volume, err := store.ResolveVolume(t.Context(), selection.ID)
	if err != nil {
		t.Fatalf("device boot image is missing from the shared volume catalog: %v", err)
	}
	if volume.Type != domain.VolumeTypeMedia || volume.Phase != domain.VolumeReady || volume.OwnerTargetID != owner.TargetID {
		t.Fatalf("unexpected shared media: %+v", volume)
	}
	want := filepath.Join(store.Dir(), "volumes", selection.ID, "disk.raw")
	if volume.Path != want {
		t.Fatalf("media path = %q, want %q", volume.Path, want)
	}
	stored, err := os.ReadFile(volume.Path)
	if err != nil || !bytes.Equal(stored, data) {
		t.Fatalf("stored media = %q, error = %v", stored, err)
	}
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
	path, err := service.Path(t.Context(), "target", selection)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if err := service.Validate(t.Context(), "target", selection); !diagnostic.IsCode(err, diagnostic.CodeConflict) {
		t.Fatalf("unexpected media access permissions accepted: %v", err)
	}
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, bytes.Repeat([]byte("x"), len(data)), 0600); err != nil {
		t.Fatal(err)
	}
	if err := service.Validate(t.Context(), "target", selection); err == nil || !diagnostic.IsCode(err, diagnostic.CodeCorrupt) {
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

type revokeOnRead struct {
	*bytes.Reader
	store *state.Store
	done  bool
}

func (r *revokeOnRead) Read(p []byte) (int, error) {
	if !r.done {
		r.done = true
		if err := r.store.SetStackDeviceLifecycle(context.Background(), "test", false); err != nil {
			return 0, err
		}
	}
	return r.Reader.Read(p)
}

func TestSharedImporterRechecksDeviceAuthorityBeforeReady(t *testing.T) {
	store, owner := fixture(t)
	data := []byte("image")
	_, err := deviceboot.NewService(store).Import(t.Context(), content(owner, data), &revokeOnRead{Reader: bytes.NewReader(data), store: store})
	if !diagnostic.IsCode(err, diagnostic.CodePermission) {
		t.Fatalf("revoked upload accepted: %v", err)
	}
	volumes, err := store.ListVolumes(t.Context())
	if err != nil || len(volumes) != 0 {
		t.Fatalf("revoked upload retained state: %v %v", volumes, err)
	}
	files, err := os.ReadDir(filepath.Join(store.Dir(), "volumes"))
	if err != nil || len(files) != 0 {
		t.Fatalf("revoked upload retained storage: %v %v", files, err)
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
			files, err := os.ReadDir(filepath.Join(store.Dir(), "volumes"))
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
	if err := store.AddVolume(t.Context(), reservedVolume(t, store, owner)); err != nil {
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

func reservedVolume(t *testing.T, store *state.Store, owner domain.DeviceBootMedia) domain.Volume {
	t.Helper()
	path, err := vmvolume.Path(store.Dir(), owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	return domain.Volume{ID: owner.ID, Name: "device-boot-" + owner.ID, Type: domain.VolumeTypeMedia,
		Path: path, Phase: domain.VolumePhase(owner.Phase), SizeBytes: owner.SizeBytes, ContentSHA256: owner.SHA256,
		OwnerTargetID: owner.TargetID, CreatedAt: time.Now().UTC(),
		OwnerDevice: &domain.DeviceMediaOwner{DeviceID: owner.DeviceID, Port: owner.Port, BindingID: owner.BindingID, Epoch: owner.Epoch}}
}

func TestDeviceAndBMCMediaShareQuota(t *testing.T) {
	store, owner := fixture(t)
	for i := range 4 {
		bmc, target := fmt.Sprintf("bmc-%d", i), fmt.Sprintf("bmc-target-%d", i)
		for _, id := range []string{bmc, target} {
			if err := store.Add(t.Context(), domain.Machine{ID: id, Name: id, State: domain.MachineStopped}); err != nil {
				t.Fatal(err)
			}
		}
		if err := store.ConfigurePowerBinding(t.Context(), bmc, target, time.Now()); err != nil {
			t.Fatal(err)
		}
		if err := store.AddVolume(t.Context(), domain.Volume{ID: bmc, Name: bmc, Path: "/unused/" + bmc,
			Type: domain.VolumeTypeMedia, Phase: domain.VolumeCreating, SizeBytes: 8 << 30, ContentSHA256: strings.Repeat("a", 64),
			OwnerBMCMachineID: bmc, OwnerTargetID: target, CreatedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	source := bytes.NewBufferString("image")
	_, err := deviceboot.NewService(store).Import(t.Context(), content(owner, []byte("image")), source)
	if !diagnostic.IsCode(err, diagnostic.CodeConflict) || source.Len() != 5 {
		t.Fatalf("shared quota error=%v remaining=%d", err, source.Len())
	}
}

func TestSharedMediaKeepsOwnerPoliciesSeparate(t *testing.T) {
	store, owner := fixture(t)
	data := []byte("device media")
	service := deviceboot.NewService(store)
	selection, err := service.Import(t.Context(), content(owner, data), bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	v, err := store.ResolveVolume(t.Context(), selection.ID)
	if err != nil || v.OwnerDevice == nil || v.OwnerDevice.DeviceID != owner.DeviceID {
		t.Fatalf("owner=%+v error=%v", v, err)
	}
	bmc := vmmedia.NewService(store)
	// An absent BMC identity must never match a device-owned row.
	binding := domain.PowerBinding{TargetMachineID: owner.TargetID}
	if list, err := bmc.List(t.Context(), binding); err != nil || len(list) != 0 {
		t.Fatalf("device leaked into BMC list=%v %v", list, err)
	}
	if _, err := bmc.Insert(t.Context(), binding, selection.ID); err == nil {
		t.Fatal("BMC inserted device-owned media")
	}
	if _, err := bmc.Destroy(t.Context(), binding, selection.ID); err == nil {
		t.Fatal("BMC destroyed device-owned media")
	}
	if _, err := vmvolume.NewService(store).Destroy(t.Context(), selection.ID); err == nil {
		t.Fatal("data-volume API destroyed device-owned media")
	}
	if _, err := service.Import(t.Context(), content(owner, data), bytes.NewReader(data)); err == nil {
		t.Fatal("second image for the same target was accepted")
	}
	if _, err := store.Update(t.Context(), owner.TargetID, func(m *domain.Machine) error {
		m.State = domain.MachineRunning
		m.Runtime = &domain.Runtime{Generation: "active", Phase: domain.RuntimeRunning}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := service.DestroyOwnedByMachine(t.Context(), owner.TargetID); !diagnostic.IsCode(err, diagnostic.CodeConflict) {
		t.Fatalf("active image removal=%v", err)
	}
	if _, err := os.Stat(v.Path); err != nil {
		t.Fatal("active backing file lost", err)
	}
	if _, err := store.Update(t.Context(), owner.TargetID, func(m *domain.Machine) error { m.State = domain.MachineStopped; m.Runtime = nil; return nil }); err != nil {
		t.Fatal(err)
	}
	if err := store.SetStackDeviceLifecycle(t.Context(), "test", false); err != nil {
		t.Fatal(err)
	}
	// Common machine cleanup must remove a device image even after revocation.
	if err := bmc.DestroyOwnedByMachine(t.Context(), owner.TargetID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(v.Path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("backing file after cleanup=%v", err)
	}
}

func TestSharedMediaValidatesAndRemovesLegacyDevicePath(t *testing.T) {
	store, owner := fixture(t)
	data := []byte("legacy image")
	owner = content(owner, data)
	owner.ID, owner.Phase = "legacy-image", "ready"
	media := reservedVolume(t, store, owner)
	media.Path = filepath.Join(store.Dir(), "device-boot", owner.ID, "media.raw")
	if err := os.MkdirAll(filepath.Dir(media.Path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(media.Path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := store.AddVolume(t.Context(), media); err != nil {
		t.Fatal(err)
	}
	service := deviceboot.NewService(store)
	if err := service.Validate(t.Context(), owner.TargetID, owner.DeviceBootSelection); err != nil {
		t.Fatal(err)
	}
	if path, err := service.Path(t.Context(), owner.TargetID, owner.DeviceBootSelection); err != nil || path != media.Path {
		t.Fatalf("legacy boot path=%q error=%v", path, err)
	}
	if err := vmmedia.NewService(store).DestroyOwnedByMachine(t.Context(), owner.TargetID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(media.Path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("legacy image remains after cleanup: %v", err)
	}
}

func TestSharedMediaResumesDeviceDeletionAfterRevocation(t *testing.T) {
	store, owner := fixture(t)
	data := []byte("image")
	selection, err := deviceboot.NewService(store).Import(t.Context(), content(owner, data), bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	media, err := store.BeginDeviceMediaVolumeRemoval(t.Context(), owner.TargetID, selection.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetStackDeviceLifecycle(t.Context(), "test", false); err != nil {
		t.Fatal(err)
	}
	if err := vmmedia.NewService(store).Reconcile(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ResolveVolume(t.Context(), selection.ID); !errors.Is(err, identifier.ErrNotFound) {
		t.Fatalf("deleting record remains after recovery: %v", err)
	}
	if _, err := os.Stat(media.Path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("deleting file remains after recovery: %v", err)
	}
}
