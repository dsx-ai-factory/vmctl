// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package godevice

import (
	"context"
	"runtime"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/subprocess"
)

func Build(ctx context.Context, source, output string) error {
	err := subprocess.Run(ctx, subprocess.Spec{Operation: "build native device", Executable: "go",
		Arguments: []string{"build", "-buildvcs=false", "-trimpath", "-buildmode=c-shared", "-o", output, "."},
		Directory: source, Environment: []string{"CGO_ENABLED=1", "GOOS=linux", "GOARCH=" + runtime.GOARCH}, CaptureOutput: true})
	if err != nil {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "native device build failed", Fields: []diagnostic.Field{{Label: "source directory", Value: source}}, Hint: "install Go and a C compiler, then retry 'vm stack build'", Cause: err}
	}
	return nil
}
