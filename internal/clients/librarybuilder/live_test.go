// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package librarybuilder

import (
	"context"
	"errors"
	"testing"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/subprocess"
)

type failingRunner struct {
	err error
}

func (r failingRunner) Run(_ context.Context, _ subprocess.Spec) error {
	return r.err
}

func TestLiveClassifiesCommandFailure(t *testing.T) {
	cause := errors.New("fixture failure")
	client := &Live{runner: failingRunner{err: cause}}
	err := client.Run(t.Context(), "library image build failed", "/repo/build/bin/vm", "image", "build")
	want := "library image build failed\n" +
		"  command: /repo/build/bin/vm\n" +
		"  system error: fixture failure"
	if err == nil || err.Error() != want {
		t.Fatalf("error = %q, want %q", err, want)
	}
	if !diagnostic.IsCode(err, diagnostic.CodeUnavailable) || !errors.Is(err, cause) {
		t.Fatalf("classification/cause = %v", err)
	}
}
