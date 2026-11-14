// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package stackbundle

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/NVIDIA/vmctl/internal/domain"
	"github.com/NVIDIA/vmctl/internal/state"
)

type testRuntime struct {
	paused bool
	fail   bool
}

func (*testRuntime) Version(context.Context, string) (string, error) { return "test-qemu", nil }
func (r *testRuntime) CaptureDisk(_ context.Context, m domain.Machine, parent, path string) error {
	if !r.paused || parent != "" {
		return errors.New("capture must follow the group pause and flatten its disk")
	}
	return os.WriteFile(path, []byte("disk:"+m.Name), 0600)
}
func (r *testRuntime) SaveExecution(_ context.Context, m domain.Machine, path string) error {
	if r.fail {
		return errors.New("capture failed")
	}
	return os.WriteFile(path, []byte("ram:"+m.Name), 0600)
}
func fixture(t *testing.T) (Service, string, *testRuntime) {
	t.Helper()
	store := state.MustNew(t.TempDir())
	if err := store.UpsertStackRegistration(t.Context(), domain.StackRegistration{Name: "cluster"}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"one", "two", "three"} {
		m := domain.Machine{ID: name, Name: name, Stack: "cluster", Arch: "x86_64", DiskPath: "/source/disk", State: domain.MachineRunning, Runtime: &domain.Runtime{}}
		if err := store.Add(t.Context(), m); err != nil {
			t.Fatal(err)
		}
	}
	runtime := &testRuntime{}
	s := Service{Store: store, Runtime: runtime}
	s.WithFrozen = func(ctx context.Context, ids []string, fn func([]domain.Machine) error) error {
		if len(ids) != 3 {
			return errors.New("missing stack member")
		}
		machines := make([]domain.Machine, 0, len(ids))
		for _, id := range ids {
			m, err := store.Update(ctx, id, func(m *domain.Machine) error { m.State = domain.MachineFrozen; return nil })
			if err != nil {
				return err
			}
			machines = append(machines, m)
		}
		runtime.paused = true
		return fn(machines)
	}
	return s, filepath.Join(t.TempDir(), "bundle"), runtime
}
func TestFreezeAndRestoreAllMachinesBeforeResume(t *testing.T) {
	s, path, _ := fixture(t)
	if err := s.Freeze(t.Context(), "cluster", path); err != nil {
		t.Fatal(err)
	}
	bundle, err := Read(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	if len(bundle.Machines) != 3 {
		t.Fatal("missing chunks")
	}
	destination := state.MustNew(t.TempDir())
	if err := os.MkdirAll(filepath.Join(destination.Dir(), "machines"), 0700); err != nil {
		t.Fatal(err)
	}
	s.Store = destination
	var events []string
	s.RestoreMachine = func(_ context.Context, id, path, accelerator string) error {
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if string(data) != "ram:"+id {
			return errors.New("wrong execution state")
		}
		events = append(events, "load:"+id)
		return nil
	}
	s.UnfreezeMachine = func(_ context.Context, id string) (domain.Machine, error) {
		events = append(events, "resume:"+id)
		return domain.Machine{}, nil
	}
	if err := s.Restore(t.Context(), path); err != nil {
		t.Fatal(err)
	}
	want := []string{"load:one", "load:three", "load:two", "resume:one", "resume:three", "resume:two"}
	if !reflect.DeepEqual(events, want) {
		t.Fatalf("events %v", events)
	}
	if err := s.Restore(t.Context(), path); err == nil {
		t.Fatal("overwrote restored stack")
	}
}
func TestFailedFreezeDoesNotPublish(t *testing.T) {
	s, path, r := fixture(t)
	r.fail = true
	if err := s.Freeze(t.Context(), "cluster", path); err == nil {
		t.Fatal("accepted failed capture")
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("published incomplete bundle: %v", err)
	}
	machines, err := s.Store.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range machines {
		if m.State != domain.MachineFrozen {
			t.Fatal("resumed on error")
		}
	}
}
func TestCorruptBundleRejectedBeforeMutation(t *testing.T) {
	s, path, _ := fixture(t)
	if err := s.Freeze(t.Context(), "cluster", path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "cluster", "one", "execution.bin"), []byte("damaged"), 0600); err != nil {
		t.Fatal(err)
	}
	store := state.MustNew(t.TempDir())
	s.Store = store
	if err := s.Restore(t.Context(), path); err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Fatalf("error %v", err)
	}
	machines, err := store.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(machines) != 0 {
		t.Fatal("mutated before verification")
	}
}
func TestBundleTraversalRejected(t *testing.T) {
	s, path, _ := fixture(t)
	if err := s.Freeze(t.Context(), "cluster", path); err != nil {
		t.Fatal(err)
	}
	b, err := Read(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	m := b.Machines["one"]
	f := m.Files["execution.bin"]
	f.Path = "../outside"
	m.Files["execution.bin"] = f
	b.Machines["one"] = m
	data, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "bundle.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Read(t.Context(), path); err == nil {
		t.Fatal("accepted traversal")
	}
}

func TestRestoreCopyFailureRemovesUnregisteredStorage(t *testing.T) {
	s, path, _ := fixture(t)
	if err := s.Freeze(t.Context(), "cluster", path); err != nil {
		t.Fatal(err)
	}
	s.Store = state.MustNew(t.TempDir())
	s.WithClaims = func(ctx context.Context, ids []string, action func(context.Context) error) error {
		if err := os.Remove(filepath.Join(path, "cluster", "one", "execution.bin")); err != nil {
			return err
		}
		return action(ctx)
	}
	if err := s.Restore(t.Context(), path); err == nil {
		t.Fatal("accepted a removed chunk")
	}
	if _, err := os.Stat(filepath.Join(s.Store.Dir(), "machines", "one")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("left unregistered machine storage: %v", err)
	}
}

func TestTPMCheckpointRequiresAndPreservesIdentityFiles(t *testing.T) {
	s, path, _ := fixture(t)
	if _, err := s.Store.Update(t.Context(), "one", func(m *domain.Machine) error { m.TPM = true; return nil }); err != nil {
		t.Fatal(err)
	}
	if err := s.Freeze(t.Context(), "cluster", path); err == nil {
		t.Fatal("accepted missing TPM state")
	}
	dir := filepath.Join(s.Store.Dir(), "machines", "one", "tpm")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"tpm2-00.permall", "vmctl-manufactured.json"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("original TPM identity"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Freeze(t.Context(), "cluster", path); err != nil {
		t.Fatal(err)
	}
	b, err := Read(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	m := b.Machines["one"]
	if !m.Spec.TPM {
		t.Fatal("lost TPM configuration")
	}
	for _, name := range []string{"tpm/tpm2-00.permall", "tpm/vmctl-manufactured.json"} {
		if _, ok := m.Files[name]; !ok {
			t.Fatalf("missing %s", name)
		}
	}
	delete(m.Files, "tpm/tpm2-00.permall")
	b.Machines["one"] = m
	data, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "bundle.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Read(t.Context(), path); err == nil {
		t.Fatal("accepted bundle with missing TPM identity")
	}
}
