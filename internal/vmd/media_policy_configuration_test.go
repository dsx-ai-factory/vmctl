// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package vmd

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestConfiguredMediaImportTimeout(t *testing.T) {
	path := filepath.Join(t.TempDir(), "media-policy.json")
	policy := `{"schema":"vmctl-virtual-media/v1","max_upload_bytes":8589934592,"import_timeout_seconds":180}`
	if err := os.WriteFile(path, []byte(policy), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("VM_VIRTUAL_MEDIA_POLICY", path)
	service := NewMediaService(nil)
	if err := service.configurePolicy(); err != nil {
		t.Fatal(err)
	}
	if got := service.operationDeadline("create", time.Second); got != 180*time.Second {
		t.Fatalf("configured media import timeout = %s, want 3m0s", got)
	}
	// The policy covers virtual media imports, not BMC firmware staging.
	if got := service.operationDeadline("firmware-stage", time.Second); got != 30*time.Minute {
		t.Fatalf("media policy changed the firmware staging timeout to %s, want 30m0s", got)
	}
	if got := service.operationDeadline("list", time.Second); got != time.Second {
		t.Fatalf("media policy changed the ordinary request timeout to %s, want 1s", got)
	}
}

func TestUnconfiguredDaemonRetainsUploadTimeout(t *testing.T) {
	t.Setenv("VM_VIRTUAL_MEDIA_POLICY", "")
	if err := os.Unsetenv("VM_VIRTUAL_MEDIA_POLICY"); err != nil {
		t.Fatal(err)
	}
	service := NewMediaService(nil)
	for _, operation := range []string{"create", "firmware-stage"} {
		if got := service.operationDeadline(operation, time.Second); got != 30*time.Minute {
			t.Fatalf("unconfigured %s timeout = %s, want 30m0s", operation, got)
		}
	}
	if err := service.configurePolicy(); err != nil {
		t.Fatal(err)
	}
	for _, operation := range []string{"create", "firmware-stage"} {
		if got := service.operationDeadline(operation, time.Second); got != 30*time.Minute {
			t.Fatalf("startup changed the unconfigured %s timeout to %s", operation, got)
		}
	}
}
