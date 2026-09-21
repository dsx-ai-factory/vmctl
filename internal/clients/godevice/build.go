// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package godevice

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/subprocess"
)

func Build(ctx context.Context, source, output string) error {
	data, err := os.ReadFile(filepath.Join(source, "device.json"))
	if err != nil {
		return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "device build manifest cannot be read", Cause: err}
	}
	var manifest struct {
		Controller bool `json:"controller"`
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "device build manifest is invalid", Cause: err}
	}
	arguments := []string{"build", "-buildvcs=false", "-trimpath"}
	if !manifest.Controller {
		arguments = append(arguments, "-buildmode=c-shared")
	}
	arguments = append(arguments, "-o", output, ".")
	err = subprocess.Run(ctx, subprocess.Spec{Operation: "build device", Executable: "go",
		Arguments: arguments,
		Directory: source, Environment: []string{"CGO_ENABLED=1", "GOOS=linux", "GOARCH=" + runtime.GOARCH}, CaptureOutput: true})
	if err != nil {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "native device build failed", Fields: []diagnostic.Field{{Label: "source directory", Value: source}}, Hint: "install Go and a C compiler, then retry 'vm stack build'", Cause: err}
	}
	return nil
}
