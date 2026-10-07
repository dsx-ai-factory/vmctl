// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package mlx5

import (
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"testing"
)

func TestProfilingParameter(t *testing.T) {
	for _, tc := range []struct {
		value            string
		configured, want bool
	}{
		{"", false, false}, {"true", true, true}, {"false", true, false},
	} {
		got, err := resolveProfiling(tc.value, tc.configured)
		if err != nil {
			t.Fatal(err)
		}
		if got != tc.want {
			t.Fatalf("enabled=%v want %v", got, tc.want)
		}
	}
	for _, value := range []string{"", "1", "yes", "invalid"} {
		enabled, err := resolveProfiling(value, true)
		const want = "mlx5 profiling setting is invalid\n  hint: set parameters.profiling to true or false"
		if enabled || !diagnostic.IsCode(err, diagnostic.CodeInvalidInput) || err.Error() != want {
			t.Fatalf("invalid parameter: enabled=%v error=%v", enabled, err)
		}
	}
}
