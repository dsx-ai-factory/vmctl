// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"sync/atomic"
	"testing"

	"github.com/nvidia-dev/vmctl/internal/app"
	"github.com/nvidia-dev/vmctl/internal/vmd"
	"github.com/nvidia-dev/vmctl/internal/vmdconfig"
)

func TestRunDaemonCommandBuildsRequestScopedCLI(t *testing.T) {
	stateDirectory := t.TempDir()
	workingDirectory := t.TempDir()
	config := vmdconfig.Default()
	config.DefaultImageRegistry = "registry.example.com"
	environment := []string{"PATH=/request/bin", "STACK_VALUE=from-request"}
	var received app.Scope
	var closes atomic.Int32
	factory := func(_ context.Context, scope app.Scope) (app.Runtime, error) {
		received = scope
		return app.Runtime{
			StateDir: scope.StateDir, VMDConfig: scope.VMDConfig,
			Machines: app.MachineService{List: func(context.Context, app.ListMachinesRequest) (app.ListMachinesResponse, error) {
				return app.ListMachinesResponse{}, nil
			}},
			Close: func() error { closes.Add(1); return nil },
		}, nil
	}
	var stdout, stderr bytes.Buffer
	code, err := RunDaemonCommand(t.Context(), factory, vmd.CommandInvocation{
		Arguments: []string{"ps"}, Directory: workingDirectory, Environment: environment,
		StateDir: stateDirectory, Configuration: config,
		Stdin: bytes.NewReader(nil), Stdout: &stdout, Stderr: &stderr,
	})
	if err != nil || code != 0 {
		t.Fatalf("RunDaemonCommand() = exit %d, %v; stderr = %q", code, err, stderr.String())
	}
	if received.StateDir != stateDirectory || received.WorkingDir != workingDirectory {
		t.Fatalf("runtime scope directories = state %q, working %q", received.StateDir, received.WorkingDir)
	}
	if received.VMDConfig != config {
		t.Fatalf("runtime config = %#v, want %#v", received.VMDConfig, config)
	}
	if !received.DaemonRequest {
		t.Fatal("runtime scope did not identify the daemon request")
	}
	if len(received.Environment) != 2 || received.Environment[1] != environment[1] {
		t.Fatalf("runtime environment = %#v, want %#v", received.Environment, environment)
	}
	if closes.Load() != 1 {
		t.Fatalf("runtime closes = %d, want 1", closes.Load())
	}
}
