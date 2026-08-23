// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package qemu

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestProcessAliveTreatsMissingPIDFileAsStopped(t *testing.T) {
	alive, err := ProcessAlive(filepath.Join(t.TempDir(), "qemu.pid"))
	if err != nil || alive {
		t.Fatalf("ProcessAlive() = %t, %v; want stopped runtime", alive, err)
	}
}

func TestProcessAliveStillRejectsInvalidPIDFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "qemu.pid")
	if err := os.WriteFile(path, []byte("not-a-pid\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ProcessAlive(path); !errors.Is(err, ErrInvalidPIDFile) {
		t.Fatalf("ProcessAlive() error = %v, want ErrInvalidPIDFile", err)
	}
}
