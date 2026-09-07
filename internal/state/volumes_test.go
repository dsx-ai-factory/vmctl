// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package state

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/nvidia-dev/vmctl/internal/domain"
)

func TestVolumeAndMachineAttachmentPersistAcrossStoreReopen(t *testing.T) {
	stateDir := t.TempDir()
	store := MustNew(stateDir)
	volume := domain.Volume{
		ID: "aa000000-0000-4000-8000-000000000031", Name: "demo/data",
		Path:      filepath.Join(store.Dir(), "volumes", "aa000000-0000-4000-8000-000000000031", "disk.raw"),
		SizeBytes: 8 << 30, Phase: domain.VolumeReady, Stack: "demo", CreatedAt: time.Unix(1, 0).UTC(),
	}
	if err := store.AddVolume(t.Context(), volume); err != nil {
		t.Fatal(err)
	}
	machine := domain.Machine{
		ID: "bb000000-0000-4000-8000-000000000031", Name: "node", State: domain.MachineStopped,
		Volumes: []domain.VolumeAttachment{{VolumeID: volume.ID, ReadOnly: true}},
	}
	if err := store.Add(t.Context(), machine); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := New(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := reopened.Close(); err != nil {
			t.Error(err)
		}
	})
	persisted, err := reopened.Resolve(t.Context(), machine.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(persisted.Volumes) != 1 || persisted.Volumes[0].VolumeID != volume.ID ||
		persisted.Volumes[0].Name != volume.Name || persisted.Volumes[0].Path != volume.Path || !persisted.Volumes[0].ReadOnly {
		t.Fatalf("persisted attachments = %#v", persisted.Volumes)
	}
	listed, err := reopened.ResolveVolume(t.Context(), volume.Name)
	if err != nil {
		t.Fatal(err)
	}
	if listed.Path != volume.Path || listed.AttachedMachineID != machine.ID || listed.AttachedMachineName != machine.Name {
		t.Fatalf("listed volume = %#v", listed)
	}
	if _, err := reopened.Remove(t.Context(), machine.ID); err != nil {
		t.Fatal(err)
	}
	replacement := domain.Machine{
		ID: "cc000000-0000-4000-8000-000000000031", Name: "replacement", State: domain.MachineStopped,
		Volumes: []domain.VolumeAttachment{{VolumeID: volume.ID}},
	}
	if err := reopened.Add(t.Context(), replacement); err != nil {
		t.Fatal(err)
	}
	reattached, err := reopened.ResolveVolume(t.Context(), volume.ID)
	if err != nil {
		t.Fatal(err)
	}
	if reattached.AttachedMachineID != replacement.ID || reattached.Path != volume.Path {
		t.Fatalf("reattached volume = %#v", reattached)
	}
}

func TestVolumeCanBelongToOnlyOneMachine(t *testing.T) {
	store := MustNew(t.TempDir())
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	volume := domain.Volume{
		ID: "aa000000-0000-4000-8000-000000000031", Name: "demo/data", Path: filepath.Join(store.Dir(), "volumes", "data.raw"),
		SizeBytes: 1 << 20, Phase: domain.VolumeReady, Stack: "demo", CreatedAt: time.Unix(1, 0).UTC(),
	}
	if err := store.AddVolume(t.Context(), volume); err != nil {
		t.Fatal(err)
	}
	for index, name := range []string{"one", "two"} {
		err := store.Add(t.Context(), domain.Machine{
			ID: "machine-" + name, Name: name, State: domain.MachineStopped,
			Volumes: []domain.VolumeAttachment{{VolumeID: volume.ID}},
		})
		if index == 0 && err != nil {
			t.Fatal(err)
		}
		if index == 1 && !errors.Is(err, ErrVolumeInUse) {
			t.Fatalf("second Add error = %v, want ErrVolumeInUse", err)
		}
	}
}
