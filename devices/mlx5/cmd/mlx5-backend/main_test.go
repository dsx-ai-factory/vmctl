// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestInvalidArgumentsNeverCreateState(t *testing.T) {
	path := filepath.Join(t.TempDir(), "firmware.db")
	for _, args := range [][]string{nil, {"init", "--state", path}, {"init", "--state", path, "--mode", "bad"}, {"init", "--state", path, "--mode", "zero-trust", "--management-bar", "resource2"}, {"serve", "--state", path, "--mode", "zero-trust", "--bar", "resource0"}} {
		err := run(t.Context(), args)
		if err == nil || err.Error() != "Invalid mlx5 backend arguments\n  hint: use 'mlx5-backend agent --bar SERVER_RESOURCE0 --packet-bar SERVER_RESOURCE1' or 'mlx5-backend query --bar SERVER_RESOURCE0'" {
			t.Fatalf("arguments %v: %v", args, err)
		}
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("invalid command created state: %v", err)
	}
}
