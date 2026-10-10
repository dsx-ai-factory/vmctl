// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"github.com/nvidia-dev/vmctl/devices/mlx5/control"
	"testing"
)

func TestControlArgumentsCannotSelectCallerOrOmitGeneration(t *testing.T) {
	for _, args := range [][]string{
		nil,
		{"query", "--bar", "/missing/resource1", "--role", "dpu"},
		{"query", "--bar", "/missing/resource1", "--generation", "1"},
		{"query", "--bar", "/missing/resource1", "--timeout", "0s"},
		{"set-mode", "--bar", "/missing/resource1", "--mode", "trusted-host"},
		{"set-mode", "--bar", "/missing/resource1", "--mode", "zero-trust", "--generation", "18446744073709551615"},
	} {
		var output bytes.Buffer
		err := run(t.Context(), args, &output)
		if err == nil || err.Error() != "Invalid mlx5 control arguments\n  hint: use 'mlx5-control query --bar CLIENT_RESOURCE1' or 'mlx5-control set-mode --bar CLIENT_RESOURCE1 --mode trusted-host|zero-trust --generation N'" {
			t.Fatalf("arguments %v: %v", args, err)
		}
		if output.Len() != 0 {
			t.Fatalf("invalid request produced result: %s", &output)
		}
	}
}

func TestDeniedModeDiagnostic(t *testing.T) {
	err := rejectedRequest(control.Response{Status: control.Denied, Snapshot: control.Snapshot{Mode: control.ZeroTrust, Generation: 2}})
	want := "Device configuration denies this operation\n  mode: zero-trust\n  generation: 2\n  hint: set devices.<name>.parameters.privilege_mode and apply the stack to change privilege mode"
	if err.Error() != want {
		t.Fatalf("diagnostic: %s", err)
	}
}
