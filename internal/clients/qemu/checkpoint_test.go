// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package qemu

import (
	"path/filepath"
	"slices"
	"testing"
)

func TestRestoreCommandLoadsExecutionWithoutRunning(t *testing.T) {
	_, args, err := commandForHost(StartRequest{Name: "restore", Architecture: "x86_64", CPUs: 1, MemoryMiB: 512, DiskPath: "/disk", RestoreExecution: "/saved/execution.bin", LeavePaused: true}, Runtime{}, "amd64")
	if err != nil {
		t.Fatal(err)
	}
	index := slices.Index(args, "-incoming")
	if index < 0 || args[index+1] != "file:/saved/execution.bin" || !slices.Contains(args, "-S") {
		t.Fatalf("unsafe restore arguments: %v", args)
	}
}
func TestExecutionCaptureRequiresPause(t *testing.T) {
	dial, wait := scriptedQMP(t, qmpTestReply{command: "query-status", result: map[string]any{"status": "running"}})
	if err := (qmpMonitor{dial: dial}).SaveExecution(t.Context(), "socket", filepath.Join(t.TempDir(), "execution")); err == nil {
		t.Fatal("captured a running guest")
	}
	wait()
}
func TestExecutionCaptureChecksMigrationResult(t *testing.T) {
	for _, status := range []string{"completed", "failed"} {
		t.Run(status, func(t *testing.T) {
			replies := []qmpTestReply{{command: "query-status", result: map[string]any{"status": "paused"}}, {command: "migrate", result: map[string]any{}}, {command: "query-migrate", result: map[string]any{"status": status, "error-desc": "device cannot migrate"}}}
			if status == "failed" {
				replies = append(replies, qmpTestReply{command: "migrate_cancel", result: map[string]any{}})
			}
			dial, wait := scriptedQMP(t, replies...)
			err := (qmpMonitor{dial: dial}).SaveExecution(t.Context(), "socket", filepath.Join(t.TempDir(), "execution"))
			wait()
			if (err == nil) != (status == "completed") {
				t.Fatalf("result %v", err)
			}
		})
	}
}

func TestRestoreWaitsForCompletedMigrationAndPausedGuest(t *testing.T) {
	dial, wait := scriptedQMP(t,
		qmpTestReply{command: "query-migrate", result: map[string]any{"status": "active"}},
		qmpTestReply{command: "query-migrate", result: map[string]any{"status": "completed"}},
		qmpTestReply{command: "query-status", result: map[string]any{"status": "paused"}},
	)
	if err := (qmpMonitor{dial: dial}).WaitRestore(t.Context(), "socket"); err != nil {
		t.Fatal(err)
	}
	wait()
}
func TestRestoreRejectsFailedMigration(t *testing.T) {
	dial, wait := scriptedQMP(t, qmpTestReply{command: "query-migrate", result: map[string]any{"status": "failed", "error-desc": "incompatible device"}})
	if err := (qmpMonitor{dial: dial}).WaitRestore(t.Context(), "socket"); err == nil {
		t.Fatal("accepted failed migration")
	}
	wait()
}

func TestDeviceCheckpointControlRequiresPausedMachine(t *testing.T) {
	dial, wait := scriptedQMP(t, qmpTestReply{command: "query-status", result: map[string]any{"status": "running"}})
	if err := (qmpMonitor{dial: dial}).SetDeviceFrozen(t.Context(), "socket", 0, true); err == nil {
		t.Fatal("froze device on running CPUs")
	}
	wait()
}
