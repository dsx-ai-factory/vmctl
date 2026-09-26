// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package godevice

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"runtime"
	"strings"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/subprocess"
)

// Compiler builds native devices from a Go main package with the host toolchain.
type Compiler struct{}

func (Compiler) Build(ctx context.Context, source, output string) error {
	return Build(ctx, source, output)
}

func (Compiler) Describe(ctx context.Context, source string) ([]byte, error) {
	return Describe(ctx, source)
}

// buildFlags select the compiled output; Inputs reports them so a change
// invalidates packages cached from earlier flags.
var buildFlags = []string{"-buildvcs=false", "-trimpath", "-ldflags=-buildid=", "-buildmode=c-shared"}

func environment() []string {
	return []string{"CGO_ENABLED=1", "GOOS=linux", "GOARCH=" + runtime.GOARCH}
}

// Build links without a build ID. The ID hashes source bytes, so it would give
// comment-only edits a new package digest and restart the device's guests.
func Build(ctx context.Context, source, output string) error {
	err := subprocess.Run(ctx, subprocess.Spec{Operation: "build native device", Executable: "go",
		Arguments: append(append([]string{"build"}, buildFlags...), "-o", output, "."),
		Directory: source, Environment: environment(), CaptureOutput: true})
	if err != nil {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "native device build failed", Fields: []diagnostic.Field{{Label: "source directory", Value: source}}, Hint: "install Go and a C compiler, fix any reported compile error, then retry", Cause: err}
	}
	return nil
}

// Describe runs the device's main package, which writes the interface declared
// by its registered setup. Callers must decode and validate the output.
func Describe(ctx context.Context, source string) ([]byte, error) {
	output, err := subprocess.Output(ctx, subprocess.Spec{Operation: "describe native device", Executable: "go",
		Arguments: []string{"run", "-buildvcs=false", "-trimpath", "."},
		Directory: source, Environment: environment(), CaptureOutput: true})
	if err != nil {
		return nil, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "native device interface cannot be generated", Fields: []diagnostic.Field{{Label: "source directory", Value: source}},
			Hint: "make main call native.WriteDescriptor(os.Stdout) and fix any reported setup error", Cause: err}
	}
	return output, nil
}

// Module is the subset of 'go list' module metadata that identifies its content.
type Module struct {
	Path    string
	Version string
	Sum     string
	Dir     string
	GoMod   string
	Replace *Module
}

// Package is the subset of 'go list -json' naming the files its build reads.
type Package struct {
	ImportPath string
	Dir        string
	Standard   bool
	Module     *Module

	GoFiles, CgoFiles, CFiles, CXXFiles, MFiles, HFiles, FFiles, SFiles, SwigFiles, SwigCXXFiles, SysoFiles, EmbedFiles []string
}

// Files lists every file of the package that the go command compiles or embeds.
func (p Package) Files() []string {
	var files []string
	for _, group := range [][]string{p.GoFiles, p.CgoFiles, p.CFiles, p.CXXFiles, p.MFiles, p.HFiles, p.FFiles, p.SFiles, p.SwigFiles, p.SwigCXXFiles, p.SysoFiles, p.EmbedFiles} {
		files = append(files, group...)
	}
	return files
}

// Inputs are the packages and toolchain settings that determine a device build.
type Inputs struct {
	Packages    []Package
	Environment map[string]string
}

// environmentInputs are the go env values that change compiled output.
var environmentInputs = []string{"GOVERSION", "GOOS", "GOARCH", "GOAMD64", "GOARM64", "GOEXPERIMENT", "GOFLAGS", "CGO_ENABLED", "CC", "CXX", "CGO_CFLAGS", "CGO_CPPFLAGS", "CGO_CXXFLAGS", "CGO_LDFLAGS", "GOTOOLCHAIN"}

func (Compiler) Inputs(ctx context.Context, source string) (Inputs, error) {
	return ListInputs(ctx, source)
}

// ListInputs asks the go command which files a device build reads, using the
// same environment as Build.
func ListInputs(ctx context.Context, source string) (Inputs, error) {
	failure := func(err error) error {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "native device build inputs cannot be listed", Fields: []diagnostic.Field{{Label: "source directory", Value: source}},
			Hint: "install Go, fix any reported package error, then retry", Cause: err}
	}
	listed, err := subprocess.Output(ctx, subprocess.Spec{Operation: "list native device inputs", Executable: "go",
		Arguments: []string{"list", "-buildvcs=false", "-deps", "-json", "."}, Directory: source, Environment: environment(), CaptureOutput: true})
	if err != nil {
		return Inputs{}, failure(err)
	}
	var inputs Inputs
	decoder := json.NewDecoder(bytes.NewReader(listed))
	for {
		var p Package
		if err := decoder.Decode(&p); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return Inputs{}, failure(err)
		}
		inputs.Packages = append(inputs.Packages, p)
	}
	settings, err := subprocess.Output(ctx, subprocess.Spec{Operation: "read native device toolchain settings", Executable: "go",
		Arguments: append([]string{"env", "-json"}, environmentInputs...), Directory: source, Environment: environment(), CaptureOutput: true})
	if err != nil {
		return Inputs{}, failure(err)
	}
	if err := json.Unmarshal(settings, &inputs.Environment); err != nil {
		return Inputs{}, failure(err)
	}
	if inputs.Environment == nil {
		return Inputs{}, failure(errors.New("go env returned no settings"))
	}
	inputs.Environment["vmctl:build-flags"] = strings.Join(buildFlags, " ")
	return inputs, nil
}
