// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES.
// SPDX-License-Identifier: MIT
package stackbundle

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/NVIDIA/vmctl/internal/domain"
	"github.com/NVIDIA/vmctl/internal/pciplan"
	"github.com/NVIDIA/vmctl/internal/state"
)

func mediaFixture(t *testing.T) (Service, string, *testRuntime) {
	t.Helper()
	s, path, r := fixture(t)
	addFixtureMedia(t, s)
	return s, path, r
}
func addFixtureMedia(t *testing.T, s Service) {
	t.Helper()
	reg, err := s.Store.StackRegistration(t.Context(), "cluster")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(reg.Source, []byte("version: '0.6'\nname: cluster\nvms:\n  two:\n    power_target: one\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = s.Store.ConfigurePowerBinding(t.Context(), "two", "one", time.Now()); err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		data := []byte(fmt.Sprintf("immutable-media-%d", i))
		id := fmt.Sprintf("media-%d", i)
		dir := filepath.Join(s.Store.Dir(), "volumes", id)
		if err = os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(dir, "disk.raw")
		if err = os.WriteFile(file, data, 0600); err != nil {
			t.Fatal(err)
		}
		v := domain.Volume{ID: id, Name: id, Path: file, Type: domain.VolumeTypeMedia, Phase: domain.VolumeReady, OwnerBMCMachineID: "two", OwnerTargetID: "one", SizeBytes: int64(len(data)), ContentSHA256: fmt.Sprintf("%x", sha256.Sum256(data)), CreatedAt: time.Now()}
		if err = s.Store.AddVolume(t.Context(), v); err != nil {
			t.Fatal(err)
		}
		if _, err = s.Store.InsertMediaVolume(t.Context(), "two", "one", id); err != nil {
			t.Fatal(err)
		}
	}
}
func TestReadOnlyBMCMediaCheckpointRoundtrip(t *testing.T) {
	s, path, _ := mediaFixture(t)
	if err := s.Freeze(t.Context(), "cluster", path); err != nil {
		t.Fatal(err)
	}
	// Exercise protected transport too; private media must not disappear there.
	protected := filepath.Join(t.TempDir(), "protected")
	if err := Protect(t.Context(), path, protected, "test-media-password"); err != nil {
		t.Fatal(err)
	}
	path = filepath.Join(t.TempDir(), "plain")
	if err := Unprotect(t.Context(), protected, path, "test-media-password"); err != nil {
		t.Fatal(err)
	}
	destination := state.MustNew(t.TempDir())
	fixtureBase(t, destination)
	s.Store = destination
	s.RestoreMachine = func(ctx context.Context, id, execution, accelerator string) error {
		m, err := destination.Resolve(ctx, id)
		if err != nil {
			return err
		}
		if id != "one" {
			return nil
		}
		if len(m.Volumes) != 2 {
			return fmt.Errorf("restored %d media attachments", len(m.Volumes))
		}
		for i, a := range m.Volumes {
			if a.MediaSlot != i || !a.ReadOnly || a.OwnerBMCID != "two" || a.OwnerTargetID != "one" {
				return fmt.Errorf("lost media identity: slot %d", i)
			}
			v, err := destination.ResolveVolume(ctx, a.VolumeID)
			if err != nil {
				return err
			}
			if a.Path != filepath.Join(destination.Dir(), "volumes", a.VolumeID, "disk.raw") || v.Path != a.Path {
				return fmt.Errorf("media path not relocated")
			}
			data, err := os.ReadFile(a.Path)
			if err != nil {
				return err
			}
			if string(data) != fmt.Sprintf("immutable-media-%d", i) {
				return fmt.Errorf("media bytes changed")
			}
		}
		return nil
	}
	s.UnfreezeMachine = func(context.Context, string) (domain.Machine, error) { return domain.Machine{}, nil }
	if err := s.Restore(t.Context(), path); err != nil {
		t.Fatal(err)
	}
}

func TestGroupBMCMediaCheckpoint(t *testing.T) {
	s, path, _ := groupFixture(t)
	addFixtureMedia(t, s)
	if err := s.Freeze(t.Context(), "cluster,fabric", path); err != nil {
		t.Fatal(err)
	}
	b, err := Read(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	if b.Version != mediaVersion || len(b.Group) != 1 || len(b.Media) != 2 {
		t.Fatal("lost grouped media")
	}
}
func TestBMCMediaPreflightRejectsChangedContentAndOutsideOwner(t *testing.T) {
	for _, mode := range []string{"content", "owner"} {
		t.Run(mode, func(t *testing.T) {
			s, path, r := mediaFixture(t)
			if mode == "content" {
				if err := os.WriteFile(filepath.Join(s.Store.Dir(), "volumes", "media-0", "disk.raw"), []byte("changed-media-00"), 0600); err != nil {
					t.Fatal(err)
				}
			} else {
				if _, err := s.Store.Update(t.Context(), "two", func(m *domain.Machine) error { m.Stack = "outside"; return nil }); err != nil {
					t.Fatal(err)
				}
			}
			if err := s.Freeze(t.Context(), "cluster", path); err == nil || r.paused {
				t.Fatalf("error=%v paused=%v", err, r.paused)
			}
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Fatal("published rejected snapshot")
			}
		})
	}
}
func TestBMCMediaRejectsTamperedMetadata(t *testing.T) {
	s, path, _ := mediaFixture(t)
	if err := s.Freeze(t.Context(), "cluster", path); err != nil {
		t.Fatal(err)
	}
	original, err := os.ReadFile(filepath.Join(path, "bundle.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"hash", "missing", "writable", "slot", "owner", "version"} {
		t.Run(mode, func(t *testing.T) {
			var b Bundle
			if err := json.Unmarshal(original, &b); err != nil {
				t.Fatal(err)
			}
			m := b.Machines["one"]
			switch mode {
			case "hash":
				v := b.Media["media-0"]
				v.Spec.ContentSHA256 = strings.Repeat("0", 64)
				b.Media["media-0"] = v
			case "missing":
				delete(b.Media, "media-0")
			case "writable":
				m.Spec.Volumes[0].ReadOnly = false
			case "slot":
				m.Spec.Volumes[1].MediaSlot = 0
			case "owner":
				m.Spec.Volumes[0].OwnerBMCID = "three"
			case "version":
				b.Version = Version
			}
			b.Machines["one"] = m
			data, err := json.Marshal(b)
			if err != nil {
				t.Fatal(err)
			}
			if err = os.WriteFile(filepath.Join(path, "bundle.json"), data, 0600); err != nil {
				t.Fatal(err)
			}
			if _, err = Read(t.Context(), path); err == nil {
				t.Fatal("accepted invalid media")
			}
		})
	}
}
func TestBMCMediaRestoreRejectsStorageConflictBeforeRegistration(t *testing.T) {
	s, path, _ := mediaFixture(t)
	if err := s.Freeze(t.Context(), "cluster", path); err != nil {
		t.Fatal(err)
	}
	s.Store = state.MustNew(t.TempDir())
	fixtureBase(t, s.Store)
	dir := filepath.Join(s.Store.Dir(), "volumes", "media-0")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	err := s.Restore(t.Context(), path)
	if err == nil || !strings.Contains(err.Error(), "restore virtual media storage already exists") {
		t.Fatal(err)
	}
	all, err := s.Store.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 0 {
		t.Fatal("registered guests before conflict validation")
	}
}

func TestBMCMediaRejectsPendingHardwareBeforePause(t *testing.T) {
	s, path, r := mediaFixture(t)
	if _, err := s.Store.Update(t.Context(), "one", func(m *domain.Machine) error {
		m.Runtime.Hardware = &pciplan.Layout{Version: 1}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	err := s.Freeze(t.Context(), "cluster", path)
	want := "checkpoint media is not attached to the running machine\n  system error: machine one: restart the machine to apply media changes"
	if err == nil || err.Error() != want || r.paused {
		t.Fatalf("error=%v paused=%v", err, r.paused)
	}
}
