// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/guestenv"
	"github.com/nvidia-dev/vmctl/internal/network"
	"github.com/nvidia-dev/vmctl/internal/reconcile"
	"github.com/nvidia-dev/vmctl/internal/state"
	"github.com/nvidia-dev/vmctl/internal/vmdconfig"
)

func TestStartupStateValidationDoesNotRecreateMissingDirectory(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "removed-state")
	err := validateStartupState(directory)
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("validateStartupState() error = %v, want missing state", err)
	}
	if _, statErr := os.Lstat(directory); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("removed state directory was recreated: %v", statErr)
	}
}

func TestRuntimeFactoryScopesMachineServiceToStore(t *testing.T) {
	directory := t.TempDir()
	factory := NewRuntimeFactory(RuntimeDependencies{HostArchitecture: "amd64"})
	runtime, err := factory(t.Context(), Scope{StateDir: directory, WorkingDir: "/work"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := runtime.Close(); err != nil {
			t.Fatal(err)
		}
	}()
	response, err := runtime.Machines.Create(t.Context(), CreateMachineRequest{Name: "node"})
	if err != nil {
		t.Fatal(err)
	}
	store := state.MustNew(directory)
	defer func() {
		if err := store.Close(); err != nil {
			t.Fatal(err)
		}
	}()
	stored, err := store.Resolve(t.Context(), response.Machine.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Name != "node" || stored.ID != response.Machine.ID {
		t.Fatalf("stored machine = %#v, response = %#v", stored, response.Machine)
	}
	publicKey, err := os.ReadFile(filepath.Join(directory, "ssh", "identity.pub"))
	if err != nil {
		t.Fatal(err)
	}
	if stored.Env[guestenv.SSHAuthorizedKeyEnvironment] != strings.TrimSpace(string(publicKey)) {
		t.Fatalf("stored environment = %#v, public key = %q", stored.Env, publicKey)
	}
}

func TestRuntimeFactoryRequiresStateDirectory(t *testing.T) {
	factory := NewRuntimeFactory(RuntimeDependencies{})
	_, err := factory(t.Context(), Scope{})
	if err == nil {
		t.Fatal("factory() error = nil")
	}
	if !diagnostic.IsCode(err, diagnostic.CodeInvalidInput) {
		t.Fatalf("factory() error = %v", err)
	}
}

func TestRuntimeFactoryRequestsBackgroundReconciliationOnlyForDaemonLists(t *testing.T) {
	synchronous := 0
	requested := 0
	factory := NewRuntimeFactory(RuntimeDependencies{
		Reconciler: func(*state.Store, network.Manager, reconcile.RestartReconciler) ReconcileRuntime {
			return func(context.Context) error {
				synchronous++
				return nil
			}
		},
		RequestReconcile: func(string, vmdconfig.VMDConfig) { requested++ },
	})
	daemon, err := factory(t.Context(), Scope{StateDir: t.TempDir(), DaemonRequest: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := daemon.Machines.List(t.Context(), ListMachinesRequest{}); err != nil {
		t.Fatal(err)
	}
	if err := daemon.Close(); err != nil {
		t.Fatal(err)
	}
	if synchronous != 0 || requested != 1 {
		t.Fatalf("daemon list reconciliations = synchronous %d, requested %d", synchronous, requested)
	}

	local, err := factory(t.Context(), Scope{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := local.Machines.List(t.Context(), ListMachinesRequest{}); err != nil {
		t.Fatal(err)
	}
	if err := local.Close(); err != nil {
		t.Fatal(err)
	}
	if synchronous != 1 || requested != 1 {
		t.Fatalf("all list reconciliations = synchronous %d, requested %d", synchronous, requested)
	}
}

func TestRuntimeFactoryIsolatesScopes(t *testing.T) {
	factory := NewRuntimeFactory(RuntimeDependencies{})
	firstDirectory := t.TempDir()
	first, err := factory(t.Context(), Scope{StateDir: firstDirectory})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := first.Close(); err != nil {
			t.Fatal(err)
		}
	}()
	secondDirectory := t.TempDir()
	second, err := factory(t.Context(), Scope{StateDir: secondDirectory})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := second.Close(); err != nil {
			t.Fatal(err)
		}
	}()
	created, err := first.Machines.Create(t.Context(), CreateMachineRequest{Name: "first"})
	if err != nil {
		t.Fatal(err)
	}
	secondStore := state.MustNew(secondDirectory)
	defer func() {
		if err := secondStore.Close(); err != nil {
			t.Fatal(err)
		}
	}()
	if _, err := secondStore.Resolve(t.Context(), created.Machine.ID); err == nil {
		t.Fatal("second scope resolved first scope's machine")
	} else if !diagnostic.IsCode(err, diagnostic.CodeNotFound) {
		t.Fatalf("second scope lookup error = %v", err)
	}
}
