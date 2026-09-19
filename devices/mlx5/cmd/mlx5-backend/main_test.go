// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/nvidia-dev/vmctl/devices/mlx5/control"
)

func TestExplicitInitializationAndNoStartupFallback(t *testing.T) {
	path := filepath.Join(t.TempDir(), "firmware.db")
	if err := run(t.Context(), []string{"serve", "--state", path, "--bar", "/missing/resource0"}); err == nil {
		t.Fatal("serve accepted missing state")
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("serve created state: %v", err)
	}
	if err := run(t.Context(), []string{"init", "--state", path, "--mode", "zero-trust"}); err != nil {
		t.Fatal(err)
	}
	if err := run(t.Context(), []string{"init", "--state", path, "--mode", "trusted-host"}); !errors.Is(err, os.ErrExist) {
		t.Fatalf("init replaced state: %v", err)
	}
	store, err := control.Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	}()
	state, err := store.Query(t.Context())
	if err != nil || state.Mode != control.ZeroTrust {
		t.Fatalf("initial state: %+v, %v", state, err)
	}
}

func TestInvalidArgumentsNeverCreateState(t *testing.T) {
	path := filepath.Join(t.TempDir(), "firmware.db")
	for _, args := range [][]string{nil, {"init", "--state", path}, {"init", "--state", path, "--mode", "bad"}, {"serve", "--state", path, "--mode", "zero-trust", "--bar", "resource0"}} {
		err := run(t.Context(), args)
		if err == nil || err.Error() != "Invalid mlx5 backend arguments\n  hint: use 'mlx5-backend init --state FILE --mode trusted-host|zero-trust' or 'mlx5-backend serve --state FILE --bar SERVER_RESOURCE0'" {
			t.Fatalf("arguments %v: %v", args, err)
		}
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("invalid command created state: %v", err)
	}
}
