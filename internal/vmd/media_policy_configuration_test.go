// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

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
	if service.UploadDeadline != 180*time.Second {
		t.Fatalf("configured media import timeout = %s, want 3m0s", service.UploadDeadline)
	}
}

func TestUnconfiguredDaemonRetainsUploadTimeout(t *testing.T) {
	t.Setenv("VM_VIRTUAL_MEDIA_POLICY", "")
	if err := os.Unsetenv("VM_VIRTUAL_MEDIA_POLICY"); err != nil {
		t.Fatal(err)
	}
	service := NewMediaService(nil)
	if service.UploadDeadline != 30*time.Minute {
		t.Fatalf("unconfigured upload timeout = %s, want 30m0s", service.UploadDeadline)
	}
	if err := service.configurePolicy(); err != nil {
		t.Fatal(err)
	}
	if service.UploadDeadline != 30*time.Minute {
		t.Fatalf("startup changed unconfigured upload timeout to %s", service.UploadDeadline)
	}
}
