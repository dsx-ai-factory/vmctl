// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package volumestorage

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/domain"
)

func mediaFixture(t *testing.T) domain.Volume {
	t.Helper()
	path, err := Path(t.TempDir(), "volume")
	if err != nil {
		t.Fatal(err)
	}
	return domain.Volume{ID: "volume", Path: path, Type: domain.VolumeTypeMedia, SizeBytes: 5,
		OwnerTargetID: "target", ContentSHA256: strings.Repeat("a", 64),
		OwnerDevice: &domain.DeviceMediaOwner{DeviceID: "device", Port: "chip", BindingID: "binding", Epoch: "epoch"}}
}

func TestMetadataMarkerPreservesOrdinaryVolumeLayout(t *testing.T) {
	for _, id := range []string{"volume", "media"} {
		root := t.TempDir()
		if HasMetadata(filepath.Join(root, "volumes", id, "disk.raw")) {
			t.Fatalf("ordinary volume %q was classified as manifest-backed media", id)
		}
		path, err := Path(root, id)
		if err != nil || !HasMetadata(path) {
			t.Fatalf("managed path=%q error=%v", path, err)
		}
	}
}

func TestMetadataPublicationIsImmutable(t *testing.T) {
	v := mediaFixture(t)
	for range 2 {
		if err := Write(v); err != nil {
			t.Fatal(err)
		}
	}
	row := domain.Volume{ID: v.ID, Path: v.Path, SizeBytes: v.SizeBytes, Type: domain.VolumeTypeData}
	got, err := Read(row)
	if err != nil || !reflect.DeepEqual(got.BootSelection(), v.BootSelection()) || got.OwnerTargetID != v.OwnerTargetID {
		t.Fatalf("read metadata=%+v error=%v", got, err)
	}
	changed := v
	changed.ContentSHA256 = strings.Repeat("b", 64)
	if err := Write(changed); !diagnostic.IsCode(err, diagnostic.CodeCorrupt) {
		t.Fatalf("replaced immutable owner: %v", err)
	}
	got, err = Read(row)
	if err != nil || got.ContentSHA256 != v.ContentSHA256 {
		t.Fatalf("failed publication changed metadata: %+v %v", got, err)
	}
	files, err := os.ReadDir(filepath.Dir(filepath.Dir(v.Path)))
	if err != nil || len(files) != 1 || files[0].Name() != MetadataFile {
		t.Fatalf("temporary metadata remains: %+v %v", files, err)
	}
}

func TestMetadataRejectsMissingCorruptAndSubstitutedOwners(t *testing.T) {
	for _, test := range []struct {
		name   string
		mutate func(*testing.T, domain.Volume, string) domain.Volume
	}{
		{"missing", func(t *testing.T, v domain.Volume, path string) domain.Volume {
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			return v
		}},
		{"invalid-json", func(t *testing.T, v domain.Volume, path string) domain.Volume {
			if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
				t.Fatal(err)
			}
			return v
		}},
		{"size", func(t *testing.T, v domain.Volume, path string) domain.Volume { v.SizeBytes++; return v }},
		{"identity", func(t *testing.T, v domain.Volume, path string) domain.Volume { v.ID = "other"; return v }},
		{"permissions", func(t *testing.T, v domain.Volume, path string) domain.Volume {
			if err := os.Chmod(path, 0644); err != nil {
				t.Fatal(err)
			}
			return v
		}},
		{"symlink", func(t *testing.T, v domain.Volume, path string) domain.Volume {
			if err := os.Rename(path, path+".old"); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(path+".old", path); err != nil {
				t.Fatal(err)
			}
			return v
		}},
		{"oversized", func(t *testing.T, v domain.Volume, path string) domain.Volume {
			if err := os.WriteFile(path, []byte(strings.Repeat(" ", 16385)), 0600); err != nil {
				t.Fatal(err)
			}
			return v
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			v := mediaFixture(t)
			if err := Write(v); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(filepath.Dir(filepath.Dir(v.Path)), MetadataFile)
			v = test.mutate(t, v, path)
			if _, err := Read(v); !diagnostic.IsCode(err, diagnostic.CodeCorrupt) {
				t.Fatalf("invalid metadata accepted: %v", err)
			}
		})
	}
}
