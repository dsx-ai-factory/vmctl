// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package media_test

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/internal/identifier"
	vmmedia "github.com/nvidia-dev/vmctl/internal/media"
	"github.com/nvidia-dev/vmctl/internal/state"
	"github.com/nvidia-dev/vmctl/internal/volumestorage"
)

func TestDeviceMediaReopensWithoutSchemaChanges(t *testing.T) {
	store, owner := fixture(t)
	payload := []byte("durable image")
	v, err := vmmedia.NewService(store).Import(t.Context(), content(owner, payload), bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened := state.MustNew(store.Dir())
	t.Cleanup(func() {
		if err := reopened.Close(); err != nil {
			t.Error(err)
		}
	})
	got, err := reopened.ResolveVolume(t.Context(), v.ID)
	if err != nil || !reflect.DeepEqual(got.BootSelection(), v.BootSelection()) || got.OwnerTargetID != v.OwnerTargetID {
		t.Fatalf("reopened volume=%+v error=%v", got, err)
	}
	if state.SchemaVersion() != 50 {
		t.Fatalf("schema changed to %d", state.SchemaVersion())
	}
	if _, err := vmmedia.NewService(reopened).ResolveBoot(t.Context(), v.OwnerTargetID, v.BootSelection()); err != nil {
		t.Fatal(err)
	}
	if err := vmmedia.NewService(reopened).DestroyOwnedByMachine(t.Context(), v.OwnerTargetID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(store.Dir(), "volumes", v.ID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("media directory after deletion: %v", err)
	}
}

func TestDeviceMediaDeletionRetainsMetadataUntilCatalogRemoval(t *testing.T) {
	store, owner := fixture(t)
	payload := []byte("interrupted deletion")
	v, err := vmmedia.NewService(store).Import(t.Context(), content(owner, payload), bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.BeginDeviceMediaVolumeRemoval(t.Context(), owner.OwnerTargetID, v.ID); err != nil {
		t.Fatal(err)
	}
	// Simulate a process stopping after payload deletion but before SQL DELETE.
	if err := os.RemoveAll(filepath.Dir(v.Path)); err != nil {
		t.Fatal(err)
	}
	got, err := store.ResolveVolume(t.Context(), v.ID)
	if err != nil || got.Phase != domain.VolumeDeleting || !reflect.DeepEqual(got.OwnerDevice, v.OwnerDevice) {
		t.Fatalf("lost cleanup owner: %+v %v", got, err)
	}
	if err := vmmedia.NewService(store).Reconcile(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ResolveVolume(t.Context(), v.ID); !errors.Is(err, identifier.ErrNotFound) {
		t.Fatalf("volume remains: %v", err)
	}
	if _, err := os.Stat(filepath.Join(store.Dir(), "volumes", v.ID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("metadata remains: %v", err)
	}
}

func TestDeviceMediaMetadataWithoutCatalogIsRecovered(t *testing.T) {
	store, owner := fixture(t)
	owner = content(owner, []byte("image"))
	owner.ID, owner.Phase = "uncommitted", domain.VolumeCreating
	v := reservedVolume(t, store, owner)
	if err := volumestorage.Write(v); err != nil {
		t.Fatal(err)
	}
	// Simulate a process stopping before INSERT, or after DELETE.
	if err := vmmedia.NewService(store).Reconcile(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(store.Dir(), "volumes", v.ID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("uncatalogued metadata remains: %v", err)
	}
}

func TestMetadataCleanupPreservesUnexpectedPayload(t *testing.T) {
	store, owner := fixture(t)
	owner = content(owner, []byte("image"))
	owner.ID, owner.Phase = "uncatalogued", domain.VolumeCreating
	v := reservedVolume(t, store, owner)
	if err := volumestorage.Write(v); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(v.Path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(v.Path, []byte("image"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := vmmedia.NewService(store).Reconcile(t.Context()); !diagnostic.IsCode(err, diagnostic.CodeCorrupt) {
		t.Fatalf("uncatalogued payload was not diagnosed: %v", err)
	}
	if got, err := os.ReadFile(v.Path); err != nil || string(got) != "image" {
		t.Fatalf("unexpected payload was removed: %q %v", got, err)
	}
}

func TestMetadataPublicationFailureLeavesNoPayload(t *testing.T) {
	store, owner := fixture(t)
	owner = content(owner, []byte("image"))
	owner.ID, owner.Phase = "uncommitted", domain.VolumeCreating
	v := reservedVolume(t, store, owner)
	if err := volumestorage.Write(v); err != nil {
		t.Fatal(err)
	}
	// A rejected retry must not overwrite the previous metadata or read bytes.
	changed := v
	changed.OwnerDevice = &domain.DeviceMediaOwner{DeviceID: v.OwnerDevice.DeviceID, Port: "chip", BindingID: "other", Epoch: v.OwnerDevice.Epoch}
	if err := volumestorage.Write(changed); !diagnostic.IsCode(err, diagnostic.CodeCorrupt) {
		t.Fatalf("changed upload replaced existing metadata: %v", err)
	}
	if _, err := os.Stat(v.Path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("metadata publication created a payload: %v", err)
	}
	if err := vmmedia.NewService(store).Reconcile(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestDeviceMediaCannotBecomeDataOrLoseItsOwner(t *testing.T) {
	store, owner := fixture(t)
	payload := []byte("owned image")
	v, err := vmmedia.NewService(store).Import(t.Context(), content(owner, payload), bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Remove(t.Context(), owner.OwnerTargetID); !diagnostic.IsCode(err, diagnostic.CodeConflict) {
		t.Fatalf("removed media owner: %v", err)
	}
	if _, err := store.Update(t.Context(), owner.OwnerTargetID, func(m *domain.Machine) error {
		m.Volumes = []domain.VolumeAttachment{{VolumeID: v.ID, Type: domain.VolumeTypeData}}
		return nil
	}); err == nil {
		t.Fatal("managed boot image attached as writable data")
	}
	if err := os.Remove(filepath.Join(store.Dir(), "volumes", v.ID, volumestorage.MetadataFile)); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ListVolumes(t.Context()); !diagnostic.IsCode(err, diagnostic.CodeCorrupt) {
		t.Fatalf("missing metadata did not fail closed: %v", err)
	}
	if _, err := store.BeginVolumeRemoval(t.Context(), v.ID); !diagnostic.IsCode(err, diagnostic.CodeCorrupt) {
		t.Fatalf("missing metadata allowed ordinary data deletion: %v", err)
	}
}
