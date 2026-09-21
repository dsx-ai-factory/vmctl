// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package devicecore

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	"github.com/nvidia-dev/vmctl/internal/lifecyclewire"
)

func TestLifecycleUnavailableWithoutLaunchGrant(t *testing.T) {
	_, err := (&services{}).Lifecycle(t.Context())
	want := "device lifecycle access is not granted\n  system error: permission denied"
	if !errors.Is(err, fs.ErrPermission) || err.Error() != want {
		t.Fatalf("error=%v", err)
	}
}

func TestAttachmentCloseCancelsPendingLifecycleConnection(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	s := &services{ctx: ctx, cancel: cancel, lifecycle: &lifecyclewire.Configuration{Socket: filepath.Join(t.TempDir(), "unavailable.sock"), Port: "host", Generation: "generation"}}
	done := make(chan error, 1)
	go func() { _, err := s.Lifecycle(t.Context()); done <- err }()
	if err := s.close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("connection=%v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("connection outlived its native attachment")
	}
}
