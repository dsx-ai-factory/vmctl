// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package vmd

import (
	"errors"
	"fmt"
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

func TestWorkerLedgerRechecksTransientOwnershipConflictBeforeClassifyingWorker(t *testing.T) {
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
	if _, err := old.Register(command); err != nil {
		t.Fatal(err)
	}

	current := NewWorkerLedger(directory, "new-generation")
	environmentPath := fmt.Sprintf("/proc/%d/environ", command.Process.Pid)
	environmentReads := 0
	current.ReadFile = func(path string) ([]byte, error) {
		if path == environmentPath {
			environmentReads++
			if environmentReads == 1 {
				return nil, nil
			}
		}
		return os.ReadFile(path)
	}
	warnings, err := current.Prepare(t.Context())
	if err != nil || len(warnings) != 0 {
		t.Fatalf("Prepare() = %v, %v", warnings, err)
	}
	if environmentReads < 2 {
		t.Fatalf("environment reads = %d, want ownership conflict rechecked", environmentReads)
	}
	waitErr := command.Wait()
	var exitErr *exec.ExitError
	if !errors.As(waitErr, &exitErr) {
		t.Fatalf("worker Wait() = %v, want signal exit", waitErr)
	}
	stopped = true
}

func TestWorkerLedgerDoesNotRegisterProcessWithoutDaemonOwnershipMarker(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "workers")
	ledger := NewWorkerLedger(directory, "generation")
	if warnings, err := ledger.Prepare(t.Context()); err != nil || len(warnings) != 0 {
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
	_, err := ledger.Register(command)
	want := fmt.Sprintf("command worker %d ownership cannot be recorded: daemon child ownership marker does not match", command.Process.Pid)
	if err == nil || err.Error() != want {
		t.Fatalf("Register() error = %v, want %q", err, want)
	}
	entries, err := os.ReadDir(directory)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("worker records = %#v, want none", entries)
	}
}

func TestWorkerLedgerRegistersValidatedLaunchEnvironmentWithoutReadingProcEnvironment(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "workers")
	ledger := NewWorkerLedger(directory, "generation")
	if warnings, err := ledger.Prepare(t.Context()); err != nil || len(warnings) != 0 {
		t.Fatalf("Prepare() = %v, %v", warnings, err)
	}
	command := exec.Command("sleep", "60")
	command.Env = append(os.Environ(), ChildEnvironment+"=1", DaemonGenerationEnvironment+"=generation")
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
	environmentPath := fmt.Sprintf("/proc/%d/environ", command.Process.Pid)
	ledger.ReadFile = func(path string) ([]byte, error) {
		if path == environmentPath {
			return nil, errors.New("proc environment must not be read during registration")
		}
		return os.ReadFile(path)
	}
	record, err := ledger.Register(command)
	if err != nil {
		t.Fatal(err)
	}
	if err := ledger.Remove(record); err != nil {
		t.Fatal(err)
	}
}

func TestWorkerLedgerDoesNotSignalProcessWhenLiveOwnershipMarkerConflicts(t *testing.T) {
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
	environmentPath := fmt.Sprintf("/proc/%d/environ", command.Process.Pid)
	current.ReadFile = func(path string) ([]byte, error) {
		if path == environmentPath {
			return nil, nil
		}
		return os.ReadFile(path)
	}
	warnings, err := current.Prepare(t.Context())
	want := fmt.Sprintf("dangling command worker %d ownership cannot be confirmed: daemon child ownership marker does not match", command.Process.Pid)
	if len(warnings) != 0 || err == nil || err.Error() != want {
		t.Fatalf("Prepare() = %v, %v, want no warnings and %q", warnings, err, want)
	}
	if err := syscall.Kill(command.Process.Pid, 0); err != nil {
		t.Fatalf("unowned process was signaled: %v", err)
	}
	// Give an accidental asynchronous signal a chance to surface.
	time.Sleep(10 * time.Millisecond)
}

func TestWorkerLedgerDoesNotSignalProcessWhenOwnershipInspectionIsIndeterminate(t *testing.T) {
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
	current.Getpgid = func(int) (int, error) { return 0, syscall.EACCES }
	warnings, err := current.Prepare(t.Context())
	want := fmt.Sprintf("inspect dangling command worker %d: inspect process group: permission denied", command.Process.Pid)
	if len(warnings) != 0 || err == nil || err.Error() != want {
		t.Fatalf("Prepare() = %v, %v, want no warnings and %q", warnings, err, want)
	}
	if err := syscall.Kill(command.Process.Pid, 0); err != nil {
		t.Fatalf("worker with indeterminate ownership was signaled: %v", err)
	}
}

func TestWorkerLedgerRejectsInvalidRecord(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "workers")
	ledger := NewWorkerLedger(directory, "generation")
	if warnings, err := ledger.Prepare(t.Context()); err != nil || len(warnings) != 0 {
		t.Fatalf("Prepare() = %v, %v", warnings, err)
	}
	path := filepath.Join(directory, "invalid.json")
	if err := os.WriteFile(path, []byte("{\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	warnings, err := ledger.Prepare(t.Context())
	if len(warnings) != 0 || err == nil {
		t.Fatalf("Prepare() = %v, %v, want terminal invalid-record error", warnings, err)
	}
	if _, statErr := os.Stat(path); statErr != nil {
		t.Fatalf("invalid record was removed: %v", statErr)
	}
}
