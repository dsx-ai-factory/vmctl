// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package stackbundle

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/NVIDIA/vmctl/internal/domain"
	"github.com/NVIDIA/vmctl/internal/state"
)

type writeBudgetRuntime struct{ *testRuntime }

const executionBytes = 8 << 20

func (*writeBudgetRuntime) SaveExecution(_ context.Context, m domain.Machine, path string, _ uint64) error {
	return os.WriteFile(path, bytes.Repeat([]byte{m.Name[0]}, executionBytes), 0600)
}

func processWriteBytes(t *testing.T) uint64 {
	t.Helper()
	data, err := os.ReadFile("/proc/self/io")
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(data), "\n") {
		if value, ok := strings.CutPrefix(line, "wchar: "); ok {
			n, err := strconv.ParseUint(value, 10, 64)
			if err != nil {
				t.Fatal(err)
			}
			return n
		}
	}
	t.Fatal("missing wchar counter in /proc/self/io")
	return 0
}

func TestProtectedRestoreWriteBudget(t *testing.T) {
	// Keep this test serial: wchar counts write-like calls across the process.
	s, bundle, runtime := fixture(t)
	s.Runtime = &writeBudgetRuntime{runtime}
	if err := s.FreezeProtected(t.Context(), "cluster", bundle, "password"); err != nil {
		t.Fatal(err)
	}
	s.Store = state.MustNew(t.TempDir())
	fixtureBase(t, s.Store)
	if err := os.MkdirAll(filepath.Join(s.Store.Dir(), "machines"), 0700); err != nil {
		t.Fatal(err)
	}
	loaded := 0
	s.RestoreMachine = func(_ context.Context, id, path, _ string) error {
		got, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if !bytes.Equal(got, bytes.Repeat([]byte{id[0]}, executionBytes)) {
			t.Fatalf("incorrect execution state for %s", id)
		}
		loaded++
		return nil
	}
	s.UnfreezeMachine = func(context.Context, string) (domain.Machine, error) { return domain.Machine{}, nil }
	before := processWriteBytes(t)
	if err := s.RestoreProtected(t.Context(), bundle, "password"); err != nil {
		t.Fatal(err)
	}
	written := processWriteBytes(t) - before
	t.Logf("restore wrote %.2f MiB for 24 MiB of execution state", float64(written)/(1<<20))
	if loaded != 3 {
		t.Fatalf("loaded %d machines, want 3", loaded)
	}
	// One pass over 24 MiB of execution state, plus ample room for database,
	// manifest, and small disk writes. A second payload pass exceeds the cap.
	const budget = 3*executionBytes + 6<<20
	if written > budget {
		t.Fatalf("protected restore wrote %.2f MiB for 24 MiB of execution state; budget %.0f MiB", float64(written)/(1<<20), float64(budget)/(1<<20))
	}
}
