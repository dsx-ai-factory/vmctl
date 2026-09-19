// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package qemu

import (
	"context"
	"errors"
	"testing"

	toolqemu "github.com/nvidia-dev/vmctl/internal/clients/qemu"
	"github.com/nvidia-dev/vmctl/internal/clients/qemu/dryrun"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
)

type versionClient struct {
	toolqemu.Client
	read func(context.Context, string) (string, error)
}

func (c versionClient) Version(ctx context.Context, arch string) (string, error) {
	return c.read(ctx, arch)
}

func TestVersionUsesConfiguredQEMUClient(t *testing.T) {
	cause := errors.New("QEMU inspection failed")
	for _, probeErr := range []error{nil, cause} {
		b := NewWithClient(versionClient{read: func(ctx context.Context, arch string) (string, error) {
			if ctx != t.Context() || arch != "arm64" {
				t.Fatal("version request lost its context or architecture")
			}
			return "9.2.4", probeErr
		}})
		version, err := b.Version(t.Context(), "arm64")
		if version != "9.2.4" || !errors.Is(err, probeErr) {
			t.Fatalf("version = %q, error = %v", version, err)
		}
	}
	_, err := NewWithClient(dryrun.New(t.TempDir())).Version(t.Context(), "amd64")
	if !diagnostic.IsCode(err, diagnostic.CodeUnavailable) || err.Error() != "QEMU version inspection is unavailable" {
		t.Fatalf("unsupported inspection = %v", err)
	}
}
