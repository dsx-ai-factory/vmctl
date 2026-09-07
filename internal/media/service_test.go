// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package media

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/internal/identifier"
	"github.com/nvidia-dev/vmctl/internal/state"
)

func TestConfigurePowerBindingDestroysOldPairMedia(t *testing.T) {
	store := state.MustNew(t.TempDir())
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	for _, machine := range []domain.Machine{
		{ID: "bmc-id", Name: "bmc", State: domain.MachineStopped},
		{ID: "target-id", Name: "target", State: domain.MachineStopped},
	} {
		if err := store.Add(t.Context(), machine); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.ConfigurePowerBinding(t.Context(), "bmc-id", "target-id", time.Unix(1, 0)); err != nil {
		t.Fatal(err)
	}
	payload := []byte("complete opaque filesystem image")
	digest := sha256.Sum256(payload)
	service := NewService(store)
	service.NewID = func() (string, error) { return "media-id", nil }
	service.Now = func() time.Time { return time.Unix(2, 0) }
	binding := domain.PowerBinding{BMCMachineID: "bmc-id", TargetMachineID: "target-id"}
	created, err := service.Create(t.Context(), binding, int64(len(payload)), hex.EncodeToString(digest[:]), bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.Insert(t.Context(), binding, created.ID); err != nil {
		t.Fatal(err)
	}
	if err := service.ConfigurePowerBinding(t.Context(), binding.BMCMachineID, "", time.Unix(3, 0)); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ResolveVolume(t.Context(), created.ID); !errors.Is(err, identifier.ErrNotFound) {
		t.Fatalf("ResolveVolume after relationship removal error = %v", err)
	}
	if _, err := store.PowerBindingForCID(t.Context(), 0); !errors.Is(err, identifier.ErrNotFound) {
		t.Fatalf("PowerBindingForCID after relationship removal error = %v", err)
	}
	if _, err := os.Stat(filepath.Dir(created.Path)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("media storage after relationship removal error = %v", err)
	}
}
