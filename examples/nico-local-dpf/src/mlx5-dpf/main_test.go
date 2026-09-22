// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import "testing"

func TestMissingBARFailsBeforeOpeningHardware(t *testing.T) {
	for _, args := range [][]string{nil, {"unknown"}, {"agent"}, {"query"}} {
		err := run(t.Context(), args)
		const expected = "Invalid mlx5 backend arguments\n  hint: use 'mlx5-dpf agent --bar SERVER_RESOURCE0 --packet-bar SERVER_RESOURCE1' or 'mlx5-dpf query --bar SERVER_RESOURCE0'"
		if err == nil || err.Error() != expected {
			t.Fatalf("arguments %v: %v", args, err)
		}
	}
}
