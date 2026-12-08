// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package vmd

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/NVIDIA/vmctl/internal/mediapolicy"
)

func TestMediaPolicyIndependentHostAdmission(t *testing.T) {
	for _, limit := range []int64{4 << 30, 8 << 30} {
		for _, size := range []int64{limit, limit + 1, 4558815232} {
			request := mediaRequest{Version: mediaProtocolVersion, Operation: "create", SizeBytes: size, SHA256: strings.Repeat("a", 64)}
			if err := validateMediaRequest(request, limit); (err != nil) != (size > limit) {
				t.Fatalf("limit=%d size=%d: %v", limit, size, err)
			}
		}
	}
}

func TestInvalidPolicyFailsBeforeReadinessAndClosesStores(t *testing.T) {
	t.Setenv(mediapolicy.Environment, filepath.Join(t.TempDir(), "missing"))
	service := NewMediaService(nil)
	closed, ready := false, false
	server := &Server{Media: service, CloseStores: func() error { closed = true; return nil }, Ready: func() error { ready = true; return nil }}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	err := server.serve(ctx, false)
	if !errors.Is(err, os.ErrNotExist) || !strings.Contains(err.Error(), os.Getenv(mediapolicy.Environment)) || !closed || ready {
		t.Fatalf("err=%v storesClosed=%v ready=%v", err, closed, ready)
	}
}
func TestConfiguredPolicyReachesBroker(t *testing.T) {
	path := filepath.Join(t.TempDir(), "policy.json")
	if err := os.WriteFile(path, []byte(`{"schema":"vmctl-virtual-media/v1","max_upload_bytes":8589934592,"import_timeout_seconds":180}`), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(mediapolicy.Environment, path)
	service := NewMediaService(nil)
	if err := service.configurePolicy(); err != nil {
		t.Fatal(err)
	}
	broker, ok := service.Broker.(*MediaBroker)
	if !ok || broker.MaximumUploadBytes != 8<<30 || service.MaximumUploadBytes != 8<<30 {
		t.Fatal("policy was not propagated", service)
	}
	// The policy covers virtual media imports, not BMC firmware staging or ordinary requests.
	for operation, want := range map[string]time.Duration{"create": 180 * time.Second, "firmware-stage": 30 * time.Minute, "list": time.Second} {
		if got := service.operationDeadline(operation, time.Second); got != want {
			t.Fatalf("%s timeout = %s, want %s", operation, got, want)
		}
	}
}

func TestUnconfiguredDaemonRetainsUploadTimeout(t *testing.T) {
	t.Setenv(mediapolicy.Environment, "")
	if err := os.Unsetenv(mediapolicy.Environment); err != nil {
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
