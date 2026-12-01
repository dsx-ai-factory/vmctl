// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package swtpm

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestClearPreservesEndorsementIdentity(t *testing.T) {
	for _, name := range []string{"tpm", "tpm,with-comma"} {
		t.Run(name, func(t *testing.T) {
			testClearPreservesEndorsementIdentity(t, name)
		})
	}
}

func testClearPreservesEndorsementIdentity(t *testing.T, stateName string) {
	t.Helper()
	for _, name := range []string{"swtpm", "tpm2_createprimary", "tpm2_nvdefine", "tpm2_getcap"} {
		if _, err := exec.LookPath(name); err != nil {
			t.Skip(name + " unavailable")
		}
	}
	// Unix socket paths are length limited.
	root, err := os.MkdirTemp("", "vtpm-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	dir := filepath.Join(root, stateName)
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(root, "sock")
	snapshot := func(before bool) []byte {
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		cmd := exec.CommandContext(ctx, "swtpm", "socket", "--tpm2", "--tpmstate", "dir=.", "--server", "type=unixio,path="+socket, "--ctrl", "type=unixio,path="+socket+".ctrl", "--flags", "not-need-init,startup-clear")
		cmd.Dir = dir
		if err := cmd.Start(); err != nil {
			cancel()
			t.Fatal(err)
		}
		defer func() { cancel(); _ = cmd.Wait(); _ = os.Remove(socket); _ = os.Remove(socket + ".ctrl") }()
		for i := 0; i < 200; i++ {
			if _, err := os.Stat(socket); err == nil {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		run := func(name string, args ...string) []byte {
			t.Helper()
			c := exec.CommandContext(ctx, name, args...)
			c.Dir = root
			c.Env = append(os.Environ(), "TPM2TOOLS_TCTI=swtpm:path="+socket)
			out, err := c.CombinedOutput()
			if err != nil {
				t.Fatalf("%s: %v: %s", name, err, out)
			}
			return out
		}
		if before {
			run("tpm2_nvdefine", "0x1500016", "-C", "o", "-s", "8")
		}
		handles := run("tpm2_getcap", "handles-nv-index")
		if bytes.Contains(bytes.ToLower(handles), []byte("1500016")) != before {
			t.Fatalf("unexpected NV handles %s", handles)
		}
		run("tpm2_createprimary", "-C", "e", "-G", "ecc", "-o", "ek.pub")
		key, err := os.ReadFile(filepath.Join(root, "ek.pub"))
		if err != nil {
			t.Fatal(err)
		}
		return key
	}
	before := snapshot(true)
	for range 2 {
		if err := StageClear(dir); err != nil {
			t.Fatal(err)
		}
	}
	if err := ApplyPendingClear(t.Context(), dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir + ".clear-pending"); !os.IsNotExist(err) {
		t.Fatalf("marker after clear: %v", err)
	}
	if !bytes.Equal(before, snapshot(false)) {
		t.Fatal("endorsement primary changed")
	}
}

func TestFailedClearRetainsRequest(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "tpm")
	if err := ApplyPendingClear(t.Context(), dir); err != nil {
		t.Fatal(err)
	}
	if err := StageClear(dir); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", t.TempDir())
	if err := ApplyPendingClear(t.Context(), dir); err == nil {
		t.Fatal("clear succeeded without emulator")
	}
	if _, err := os.Stat(dir + ".clear-pending"); err != nil {
		t.Fatal(err)
	}
}
