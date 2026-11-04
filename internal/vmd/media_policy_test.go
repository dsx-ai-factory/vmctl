// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package vmd

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nvidia-dev/vmctl/internal/mediapolicy"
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
	if !ok || broker.MaximumUploadBytes != 8<<30 || service.MaximumUploadBytes != 8<<30 || service.UploadDeadline.Seconds() != 180 {
		t.Fatal("policy was not propagated", service)
	}
}
