// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"testing"

	"github.com/awrenn/vm/internal/diagnostic"
)

func TestRuntimeFactoryScopesMachineServiceToStore(t *testing.T) {
	factory := NewRuntimeFactory(RuntimeDependencies{HostArchitecture: "amd64"})
	runtime, err := factory(t.Context(), Scope{StateDir: t.TempDir(), WorkingDir: "/work"})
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
	stored, err := runtime.Store.Resolve(t.Context(), response.Machine.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Name != "node" || stored.ID != response.Machine.ID {
		t.Fatalf("stored machine = %#v, response = %#v", stored, response.Machine)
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

func TestRuntimeFactoryIsolatesScopes(t *testing.T) {
	factory := NewRuntimeFactory(RuntimeDependencies{})
	first, err := factory(t.Context(), Scope{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := first.Close(); err != nil {
			t.Fatal(err)
		}
	}()
	second, err := factory(t.Context(), Scope{StateDir: t.TempDir()})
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
	if _, err := second.Store.Resolve(t.Context(), created.Machine.ID); err == nil {
		t.Fatal("second scope resolved first scope's machine")
	} else if !diagnostic.IsCode(err, diagnostic.CodeNotFound) {
		t.Fatalf("second scope lookup error = %v", err)
	}
}
