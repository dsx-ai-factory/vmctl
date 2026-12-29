// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/NVIDIA/vmctl/internal/domain"
	"github.com/NVIDIA/vmctl/internal/reconcile/process"
	"github.com/NVIDIA/vmctl/internal/subprocess"
)

const bridgeTestID = "454f0000-0000-4000-8000-000000000000"
const bridgeStopped = `{"id":"` + bridgeTestID + `","name":"unit","state":"stopped"}`

func TestBridgeClientFile(t *testing.T) {
	if _, err := openBridgeClient("vm"); err == nil || err.Error() != "EquipmentBridge requires an absolute power client path" {
		t.Fatalf("relative executable: %v", err)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "vm")
	if err := os.WriteFile(path, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{dir, path} {
		if _, err := openBridgeClient(bad); err == nil || err.Error() != "EquipmentBridge power client must be an executable regular file\n  client path: "+bad {
			t.Fatalf("invalid executable: %v", err)
		}
	}
	if err := os.Chmod(path, 0700); err != nil {
		t.Fatal(err)
	}
	vm, err := openBridgeClient(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := vm.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := os.Rename(path, path+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("new"), 0700); err != nil {
		t.Fatal(err)
	}
	b := &bridgeClient{vm: vm, dir: dir}
	b.output = func(_ context.Context, s subprocess.Spec) ([]byte, error) {
		if s.Executable != "/proc/self/fd/3" || !slices.Equal(s.ExtraFiles, []*os.File{vm}) {
			t.Fatal("power executable was not pinned")
		}
		current, err := s.ExtraFiles[0].Stat()
		if err != nil || current.Size() != 8 {
			t.Fatalf("executable changed: %v, %v", current, err)
		}
		return []byte(`{"machines":[` + bridgeStopped + `]}`), nil
	}
	if _, err := b.Inspect(t.Context(), "unit"); err != nil {
		t.Fatal(err)
	}
}

func TestBridgeClientActions(t *testing.T) {
	var actual []string
	b := &bridgeClient{dir: "/state dir", output: func(_ context.Context, s subprocess.Spec) ([]byte, error) {
		actual = s.Arguments
		return []byte(`{"machines":[` + bridgeStopped + `]}`), nil
	}}
	if err := b.Apply(t.Context(), bridgeTestID, "On"); err == nil || actual != nil {
		t.Fatal("accepted action before binding")
	}
	m, err := b.Inspect(t.Context(), "unit")
	if err != nil || m.ID != bridgeTestID || m.State != domain.MachineStopped || !slices.Equal(actual, []string{"--state-dir", b.dir, "ps", "--format", "json"}) {
		t.Fatalf("select machine: %q, %v", actual, err)
	}
	for action, args := range map[string][]string{
		"On": {"start"}, "GracefulShutdown": {"stop"}, "ForceOff": {"kill"},
		"ForceRestart": {"restart", "--force"}, "PowerCycle": {"restart", "--force"},
	} {
		actual = nil
		want := append(append([]string{"--state-dir", b.dir}, args...), bridgeTestID)
		if err := b.Apply(t.Context(), bridgeTestID, action); err != nil || !slices.Equal(actual, want) {
			t.Fatalf("%s: got %q, %v, want %q", action, actual, err, want)
		}
	}
	actual = nil
	if err := b.Apply(t.Context(), "unit", "On"); err == nil || err.Error() != "EquipmentBridge power command does not match the bound machine" {
		t.Fatalf("unpinned ID: %v", err)
	}
	if err := b.Apply(t.Context(), bridgeTestID, "destroy"); err == nil || err.Error() != "EquipmentBridge power command is unsupported" {
		t.Fatalf("unsafe action: %v", err)
	}
	if _, err := b.Inspect(t.Context(), "--help"); err == nil || actual != nil {
		t.Fatal("sent unsafe arguments")
	}
}

func TestBridgeClientObservation(t *testing.T) {
	const running = `{"id":"` + bridgeTestID + `","name":"unit","state":"running","runtime":{"pid":42,"pid_file":"/run/unit.pid","process_start_time":50,"phase":"running","host_boot_id":"test","boot_id":"boot"}}`
	ps := `{"machines":[` + running + `]}`
	inspect := bridgeStopped
	calls := 0
	observed := process.Identity{PID: 42, StartTime: 50, HostBootID: "test"}
	b := &bridgeClient{output: func(_ context.Context, s subprocess.Spec) ([]byte, error) {
		calls++
		if s.Arguments[2] == "ps" {
			return []byte(ps), nil
		}
		if !slices.Equal(s.Arguments[2:], []string{"inspect", bridgeTestID}) {
			t.Fatalf("unexpected request %q", s.Arguments)
		}
		return []byte(inspect), nil
	}, observe: func(path string) (process.Identity, bool, error) {
		if path != "/run/unit.pid" {
			t.Fatalf("unexpected PID file %q", path)
		}
		return observed, true, nil
	}}
	m, err := b.Inspect(t.Context(), strings.ToUpper(bridgeTestID))
	if err != nil || m.Runtime == nil || m.Runtime.BootID != "boot" || calls != 1 {
		t.Fatalf("running inspection failed: %v", err)
	}
	observed.StartTime++
	if _, err := b.Inspect(t.Context(), bridgeTestID); err == nil || err.Error() != "EquipmentBridge could not verify the running machine\n  machine: "+bridgeTestID {
		t.Fatalf("reused PID: %v", err)
	}
	ps = `{"machines":[]}`
	m, err = b.Inspect(t.Context(), bridgeTestID)
	if err != nil || m.State != domain.MachineStopped || calls != 4 {
		t.Fatalf("missing stopped VM: %v", err)
	}
	inspect = strings.Replace(bridgeStopped, bridgeTestID, "12345678-1234-1234-1234-123456789abc", 1)
	if _, err := b.Inspect(t.Context(), bridgeTestID); err == nil || err.Error() != "EquipmentBridge power client returned a different machine" {
		t.Fatalf("machine replaced: %v", err)
	}
	ps = `{"machines":[` + bridgeStopped + "," + bridgeStopped + `]}`
	if _, err := b.Inspect(t.Context(), bridgeTestID); err == nil || err.Error() != "EquipmentBridge machine selection is ambiguous" {
		t.Fatalf("duplicate identity: %v", err)
	}
	cause := errors.New("private client failure")
	b.output = func(context.Context, subprocess.Spec) ([]byte, error) { return nil, cause }
	if _, err := b.Inspect(t.Context(), bridgeTestID); !errors.Is(err, cause) || err.Error() != "EquipmentBridge power client failed\n  operation: ps" {
		t.Fatalf("client failure: %v", err)
	}
}
