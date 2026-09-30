// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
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
