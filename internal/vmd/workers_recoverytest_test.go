// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build recoverytest

package vmd

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
)

func TestWorkerLedgerRemovesRecordWhenWorkerExitsDuringOwnershipInspection(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "workers")
	old := NewWorkerLedger(directory, "old-generation")
	if warnings, err := old.Prepare(t.Context()); err != nil || len(warnings) != 0 {
		t.Fatalf("Prepare() = %v, %v", warnings, err)
	}

	command := exec.Command("sleep", "60")
	command.Env = append(os.Environ(), ChildEnvironment+"=1", DaemonGenerationEnvironment+"=old-generation")
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	reaped := false
	t.Cleanup(func() {
		if reaped {
			return
		}
		killErr := syscall.Kill(-command.Process.Pid, syscall.SIGKILL)
		waitErr := command.Wait()
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) {
			waitErr = nil
		}
		if err := errors.Join(killErr, waitErr); err != nil && !errors.Is(err, syscall.ESRCH) {
			t.Errorf("cleanup worker: %v", err)
		}
	})

	if _, err := old.Register(command); err != nil {
		t.Fatal(err)
	}

	transitioned := false
	var transitionErr error
	current := NewWorkerLedger(directory, "new-generation")
	current.Getpgid = func(pid int) (int, error) {
		transitioned = true
		killErr := syscall.Kill(-pid, syscall.SIGKILL)
		waitErr := command.Wait()
		reaped = true
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) {
			waitErr = nil
		}
		if err := errors.Join(killErr, waitErr); err != nil && !errors.Is(err, syscall.ESRCH) {
			transitionErr = err
			return 0, err
		}
		return syscall.Getpgid(pid)
	}

	warnings, err := current.Prepare(t.Context())
	if transitionErr != nil {
		t.Fatalf("inject worker exit: %v", transitionErr)
	}
	if !transitioned {
		t.Fatal("worker exit was not injected during ownership inspection")
	}
	if err != nil || len(warnings) != 0 {
		t.Fatalf("Prepare() = %v, %v; want exited worker classified as stale", warnings, err)
	}

	entries, err := os.ReadDir(directory)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("worker records = %#v, want none", entries)
	}
}
