// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/awrenn/vm/internal/app"
	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/state"
)

func TestInjectedRuntimeFactoryReceivesScopeAndMachineIntent(t *testing.T) {
	stateDir := t.TempDir()
	store := state.MustNew(stateDir)
	var receivedScope app.Scope
	var receivedRequest app.CreateMachineRequest
	closed := false
	factory := app.RuntimeFactory(func(_ context.Context, scope app.Scope) (app.Runtime, error) {
		receivedScope = scope
		return app.Runtime{
			Store: store,
			Machines: app.MachineService{Create: func(_ context.Context, request app.CreateMachineRequest) (app.CreateMachineResponse, error) {
				receivedRequest = request
				return app.CreateMachineResponse{Machine: domain.Machine{ID: "created-id", Name: request.Name}}, nil
			}},
			Close: func() error {
				closed = true
				return store.Close()
			},
		}, nil
	})
	var stdout, stderr bytes.Buffer
	command := NewWithRuntimeFactory(&stdout, &stderr, factory)
	code := command.Run(t.Context(), []string{
		"--state-dir", stateDir, "create", "--name", "node", "--network", "data",
		"--ip", "data:10.81.0.11/24", "--mac", "data:02-00-00-00-80-11",
	})
	if code != 0 {
		t.Fatalf("Run() code = %d, stderr = %q", code, stderr.String())
	}
	wantDir, err := filepath.Abs(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	workingDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if receivedScope.StateDir != wantDir || receivedScope.WorkingDir != workingDir {
		t.Fatalf("scope = %#v, want state %q and working directory %q", receivedScope, wantDir, workingDir)
	}
	wantIPs := []app.MachineNetworkValue{{Network: "data", Value: "10.81.0.11/24"}}
	wantMACs := []app.MachineNetworkValue{{Network: "data", Value: "02-00-00-00-80-11"}}
	if receivedRequest.Name != "node" || !reflect.DeepEqual(receivedRequest.Networks, []string{"data"}) ||
		!reflect.DeepEqual(receivedRequest.NetworkIPs, wantIPs) || !reflect.DeepEqual(receivedRequest.NetworkMACs, wantMACs) {
		t.Fatalf("request = %#v", receivedRequest)
	}
	if stdout.String() != "created-id\n" || !closed {
		t.Fatalf("stdout = %q, closed = %t", stdout.String(), closed)
	}
}

func TestStatelessCommandDoesNotOpenRuntime(t *testing.T) {
	opened := false
	factory := app.RuntimeFactory(func(context.Context, app.Scope) (app.Runtime, error) {
		opened = true
		return app.Runtime{}, nil
	})
	var stdout, stderr bytes.Buffer
	command := NewWithRuntimeFactory(&stdout, &stderr, factory)
	if code := command.Run(t.Context(), []string{"help"}); code != 0 {
		t.Fatalf("Run() code = %d, stderr = %q", code, stderr.String())
	}
	if opened {
		t.Fatal("stateless help opened the application runtime")
	}
}

func TestNilRuntimeFactoryRejectsStatefulCommand(t *testing.T) {
	var stdout, stderr bytes.Buffer
	command := NewWithRuntimeFactory(&stdout, &stderr, nil)
	if code := command.Run(t.Context(), []string{"--state-dir", t.TempDir(), "create", "--name", "node"}); code != 1 {
		t.Fatalf("Run() code = %d, stderr = %q", code, stderr.String())
	}
	if got := stderr.String(); got != "vm: application runtime is unavailable\n" {
		t.Fatalf("stderr = %q", got)
	}
	if strings.TrimSpace(stdout.String()) != "" {
		t.Fatalf("stdout = %q", stdout.String())
	}
}
