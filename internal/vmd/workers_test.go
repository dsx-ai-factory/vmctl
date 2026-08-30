// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package vmd

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/nvidia-dev/vmctl/internal/vmdconfig"
)

func TestWorkerLedgerPrunesValidatedPriorGenerationProcessGroup(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "workers")
	old := NewWorkerLedger(directory, "old-generation")
	if warnings, err := old.Prepare(t.Context()); err != nil || len(warnings) != 0 {
		t.Fatalf("Prepare() = %v, %v", warnings, err)
	}
	command := exec.Command("sh", "-c", "while :; do sleep 60; done")
	command.Env = append(os.Environ(), ChildEnvironment+"=1", DaemonGenerationEnvironment+"=old-generation")
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	stopped := false
	defer func() {
		if stopped {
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
	}()
	config := vmdconfig.Default()
	config.WorkerTerminationTimeout = 47 * time.Millisecond
	record, err := old.Register(command, config)
	if err != nil {
		t.Fatal(err)
	}
	if record.TerminationTimeout != config.WorkerTerminationTimeout {
		t.Fatalf("worker termination timeout = %s, want %s", record.TerminationTimeout, config.WorkerTerminationTimeout)
	}

	current := NewWorkerLedger(directory, "new-generation")
	warnings, err := current.Prepare(t.Context())
	if err != nil || len(warnings) != 0 {
		t.Fatalf("Prepare() = %v, %v", warnings, err)
	}
	waitErr := command.Wait()
	var exitErr *exec.ExitError
	if !errors.As(waitErr, &exitErr) {
		t.Fatalf("worker Wait() = %v, want signal exit", waitErr)
	}
	stopped = true
	entries, err := os.ReadDir(directory)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("worker records = %#v, want none", entries)
	}
}

func TestWorkerLedgerDoesNotSignalProcessWithoutDaemonOwnershipMarker(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "workers")
	old := NewWorkerLedger(directory, "old-generation")
	if warnings, err := old.Prepare(t.Context()); err != nil || len(warnings) != 0 {
		t.Fatalf("Prepare() = %v, %v", warnings, err)
	}
	command := exec.Command("sleep", "60")
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		killErr := syscall.Kill(-command.Process.Pid, syscall.SIGKILL)
		waitErr := command.Wait()
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) {
			waitErr = nil
		}
		if err := errors.Join(killErr, waitErr); err != nil && !errors.Is(err, syscall.ESRCH) {
			t.Errorf("cleanup worker: %v", err)
		}
	}()
	if _, err := old.Register(command); err != nil {
		t.Fatal(err)
	}

	current := NewWorkerLedger(directory, "new-generation")
	warnings, err := current.Prepare(t.Context())
	if err != nil || len(warnings) != 1 {
		t.Fatalf("Prepare() = %v, %v", warnings, err)
	}
	if err := syscall.Kill(command.Process.Pid, 0); err != nil {
		t.Fatalf("unowned process was signaled: %v", err)
	}
	// Give an accidental asynchronous signal a chance to surface.
	time.Sleep(10 * time.Millisecond)
}
