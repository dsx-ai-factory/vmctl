// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package godevice

import (
	"context"
	"encoding/json"
	"errors"
	"runtime"
	"strings"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/subprocess"
)

// SDKModule is the import path the device SDK is resolved from.
const SDKModule = "github.com/nvidia-dev/vmctl"

// Compiler builds native devices from a Go main package with the host toolchain.
type Compiler struct{}

// Module selects a device's main package within a private copy of its Go
// module. Root is that copy, which Compiler edits to require the SDK from
// SDK, a directory given relative to Root so that the path recorded in the
// library's build information does not depend on where the SDK is stored.
type Module struct {
	Source string
	Root   string
	SDK    string
}

// buildFlags select the compiled output; Toolchain reports them so a change
// invalidates packages cached from earlier flags. The build ID is omitted
// because it hashes source bytes, so it would give comment-only edits a new
// package digest and restart the device's guests.
var buildFlags = []string{"-buildvcs=false", "-trimpath", "-ldflags=-buildid=", "-buildmode=c-shared"}

func environment() []string {
	// A go.work file must not redirect the device or SDK modules.
	return []string{"CGO_ENABLED=1", "GOOS=linux", "GOARCH=" + runtime.GOARCH, "GOWORK=off"}
}

// Build compiles source against the module requirements it declares. Tests
// use it for devices inside a vmctl checkout; vm uses Compiler.Build.
func Build(ctx context.Context, source, output string) error {
	return build(ctx, source, nil, output)
}

func build(ctx context.Context, source string, modfile []string, output string) error {
	arguments := append(append(append([]string{"build"}, modfile...), buildFlags...), "-o", output, ".")
	err := subprocess.Run(ctx, subprocess.Spec{Operation: "build native device", Executable: "go",
		Arguments: arguments, Directory: source, Environment: environment(), CaptureOutput: true})
	if err != nil {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "native device build failed", Fields: []diagnostic.Field{{Label: "source directory", Value: source}}, Hint: "install Go and a C compiler, fix any reported compile error, then retry", Cause: err}
	}
	return nil
}

func (Compiler) Build(ctx context.Context, module Module, output string) error {
	modfile, err := module.modfile(ctx)
	if err != nil {
		return err
	}
	return build(ctx, module.Source, modfile, output)
}

// Describe runs the device's main package, which writes the interface declared
// by its registered setup. Callers must decode and validate the output.
func (Compiler) Describe(ctx context.Context, module Module) ([]byte, error) {
	modfile, err := module.modfile(ctx)
	if err != nil {
		return nil, err
	}
	output, err := subprocess.Output(ctx, subprocess.Spec{Operation: "describe native device", Executable: "go",
		Arguments: append(append([]string{"run"}, modfile...), "-buildvcs=false", "-trimpath", "."),
		Directory: module.Source, Environment: environment(), CaptureOutput: true})
	if err != nil {
		return nil, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "native device interface cannot be generated", Fields: []diagnostic.Field{{Label: "source directory", Value: module.Source}},
			Hint: "make main call native.WriteDescriptor(os.Stdout) and fix any reported setup error", Cause: err}
	}
	return output, nil
}

// modfile makes the module copy require the SDK from Module.SDK and returns
// the go command flags that let it complete the copy's go.sum.
func (m Module) modfile(ctx context.Context) ([]string, error) {
	err := subprocess.Run(ctx, subprocess.Spec{Operation: "select device SDK", Executable: "go",
		Arguments: []string{"mod", "edit", "-require=" + SDKModule + "@v0.0.0", "-replace=" + SDKModule + "=" + m.SDK},
		Directory: m.Root, Environment: environment(), CaptureOutput: true})
	if err != nil {
		return nil, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "device module cannot use the vmctl device SDK", Fields: []diagnostic.Field{{Label: "source directory", Value: m.Source}}, Cause: err}
	}
	return []string{"-mod=mod"}, nil
}

// environmentInputs are the go env values that change compiled output.
var environmentInputs = []string{"GOVERSION", "GOOS", "GOARCH", "GOAMD64", "GOARM64", "GOEXPERIMENT", "GOFLAGS", "CGO_ENABLED", "CC", "CXX", "CGO_CFLAGS", "CGO_CPPFLAGS", "CGO_CXXFLAGS", "CGO_LDFLAGS", "GOTOOLCHAIN"}

// Toolchain reports the toolchain settings and build flags that determine a
// device build from source, using the same environment as Build.
func (Compiler) Toolchain(ctx context.Context, source string) (map[string]string, error) {
	settings, err := subprocess.Output(ctx, subprocess.Spec{Operation: "read native device toolchain settings", Executable: "go",
		Arguments: append([]string{"env", "-json"}, environmentInputs...), Directory: source, Environment: environment(), CaptureOutput: true})
	failure := func(err error) error {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "native device toolchain cannot be inspected", Fields: []diagnostic.Field{{Label: "source directory", Value: source}},
			Hint: "install Go, then retry", Cause: err}
	}
	if err != nil {
		return nil, failure(err)
	}
	var toolchain map[string]string
	if err := json.Unmarshal(settings, &toolchain); err != nil {
		return nil, failure(err)
	}
	if toolchain == nil {
		return nil, failure(errors.New("go env returned no settings"))
	}
	toolchain["vmctl:build-flags"] = strings.Join(buildFlags, " ")
	return toolchain, nil
}
