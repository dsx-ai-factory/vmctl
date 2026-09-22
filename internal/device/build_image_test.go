// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package device

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/google/go-containerregistry/pkg/name"
	"github.com/nvidia-dev/vmctl/internal/deviceartifact"
	"github.com/nvidia-dev/vmctl/internal/deviceartifact/devicetest"
	"github.com/nvidia-dev/vmctl/internal/domain"
)

func sourceImageFixture(t *testing.T) (Service, domain.VirtualDevice, name.Reference) {
	t.Helper()
	s, ref, _ := imageService(t, true)
	bundle, err := devicetest.Bundle("amd64")
	if err != nil {
		t.Fatal(err)
	}
	bundle.Metadata.Device.Filesystem = true
	descriptor, err := json.Marshal(bundle.Metadata.Device)
	if err != nil {
		t.Fatal(err)
	}
	source := t.TempDir()
	if err := os.WriteFile(filepath.Join(source, "device.json"), descriptor, 0600); err != nil {
		t.Fatal(err)
	}
	s.Build = func(_ context.Context, _ string, output string) error {
		return os.WriteFile(output, []byte("source-built library"), 0600)
	}
	original, err := s.Ensure(t.Context(), "lab", "simple0", source)
	if err != nil {
		t.Fatal(err)
	}
	s.Build = func(context.Context, string, string) error {
		t.Fatal("migration invoked the source compiler")
		return nil
	}
	return s, original, ref
}

func TestPrepareImageMigratesBuildWithoutReplacingIdentity(t *testing.T) {
	s, original, ref := sourceImageFixture(t)
	retained := filepath.Join(s.Store.Dir(), "devices", original.ID, "files", "retained")
	if err := os.WriteFile(retained, []byte("device data"), 0600); err != nil {
		t.Fatal(err)
	}
	candidate, err := s.PrepareImage(t.Context(), "lab", "simple0", ref.Name())
	if err != nil {
		t.Fatal(err)
	}
	if candidate.Build != "" || candidate.Image != ref.Name() || !deviceartifact.ValidDigest(candidate.ImageDigest) || candidate.Library == original.Library {
		t.Fatal("source build was not staged as an image")
	}
	saved, err := s.Resolve(t.Context(), original.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(saved, original) {
		t.Fatal("preparation changed the source-built identity")
	}
	if err := s.Store.UpdateDeviceImages(t.Context(), "lab", []domain.DeviceImageUpdate{{Expected: original, Desired: candidate}}); err != nil {
		t.Fatal(err)
	}
	s.Packages.Registry = nil
	again, err := s.EnsureImage(t.Context(), "lab", "simple0", ref.Name())
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(again, candidate) || !reflect.DeepEqual(again.Ports, original.Ports) {
		t.Fatal("migration did not preserve the identity and peer credentials")
	}
	data, err := os.ReadFile(retained)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "device data" {
		t.Fatal("migration changed persistent device files")
	}
	_, err = s.Ensure(t.Context(), "lab", "simple0", original.Build)
	const want = "device declaration changed\n  hint: run 'vm stack down' before rebuilding the device"
	if err == nil || err.Error() != want {
		t.Fatalf("image-to-build conversion: %v", err)
	}
}

func TestPrepareImageRejectsIncompatibleBuildMigration(t *testing.T) {
	s, original, ref := sourceImageFixture(t)
	bundle, err := devicetest.Bundle("amd64") // No filesystem capability.
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Packages.Registry.Push(t.Context(), ref, []deviceartifact.Bundle{bundle}, true); err != nil {
		t.Fatal(err)
	}
	_, err = s.PrepareImage(t.Context(), "lab", "simple0", ref.Name())
	const want = "device image is incompatible with its saved identity\n  device: lab/simple0\n  hint: use an image with the same device descriptor or run 'vm stack down' before recreating the device"
	if err == nil || err.Error() != want {
		t.Fatalf("incompatible migration: %v", err)
	}
	saved, err := s.Resolve(t.Context(), original.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(saved, original) {
		t.Fatal("incompatible image changed the source-built identity")
	}
}
