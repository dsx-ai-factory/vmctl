// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/nvidia-dev/vmctl/internal/mediapolicy"
)

func TestMediaPolicyCommand(t *testing.T) {
	path := filepath.Join(t.TempDir(), "policy.json")
	data := []byte(`{"schema":"vmctl-virtual-media/v1","max_upload_bytes":8589934592,"import_timeout_seconds":180}`)
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(mediapolicy.Environment, path)
	var stdout, stderr bytes.Buffer
	code := run([]string{"--media-policy"}, &stdout, &stderr)
	want := fmt.Sprintf("BMC virtual media policy: schema=vmctl-virtual-media/v1 max_upload_bytes=8589934592 import_timeout_seconds=180 sha256=%x\n", sha256.Sum256(data))
	if code != 0 || stdout.String() != want || stderr.Len() != 0 {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
}

func TestInvalidPolicyStopsBeforeCommand(t *testing.T) {
	path := filepath.Join(t.TempDir(), "policy.json")
	if err := os.WriteFile(path, []byte(`{}`), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(mediapolicy.Environment, path)
	var stdout, stderr bytes.Buffer
	code := run([]string{"domstate", "power-target"}, &stdout, &stderr)
	want := "BMC virtual media policy field is missing\n  required field: schema\n"
	if code != 1 || stdout.Len() != 0 || stderr.String() != want {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
}
