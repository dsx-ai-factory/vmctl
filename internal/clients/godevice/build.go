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

// Compiler builds native devices from a Go main package. Resolve selects a
// managed go executable, run with GOTOOLCHAIN=local so that it never switches
// or downloads toolchains; without one, go from PATH is used.
type Compiler struct {
	Resolve func() (string, error)
}

// setupHint is where missing build tools come from.
const setupHint = "sudo vm host setup --apply --device-builds"

type goCommand struct {
	executable  string
	environment []string
}

func (c Compiler) command() (goCommand, error) {
	command := goCommand{executable: "go", environment: environment()}
	if c.Resolve == nil {
		return command, nil
	}
	managed, err := c.Resolve()
	if err != nil || managed == "" {
		return command, err
	}
	command.executable = managed
	command.environment = append(command.environment, "GOTOOLCHAIN=local")
	return command, nil
}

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
	return build(ctx, goCommand{executable: "go", environment: environment()}, source, nil, output)
}

func build(ctx context.Context, command goCommand, source string, modfile []string, output string) error {
	arguments := append(append(append([]string{"build"}, modfile...), buildFlags...), "-o", output, ".")
	err := subprocess.Run(ctx, subprocess.Spec{Operation: "build native device", Executable: command.executable,
		Arguments: arguments, Directory: source, Environment: command.environment, CaptureOutput: true})
	if err != nil {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "native device build failed", Fields: []diagnostic.Field{{Label: "source directory", Value: source}},
			Hint: "fix any reported compile error; if Go or a C compiler is missing, run '" + setupHint + "', then retry", Cause: err}
	}
	return nil
}

func (c Compiler) Build(ctx context.Context, module Module, output string) error {
	command, err := c.command()
	if err != nil {
		return err
	}
	modfile, err := module.modfile(ctx, command)
	if err != nil {
		return err
	}
	return build(ctx, command, module.Source, modfile, output)
}

// Describe runs the device's main package, which writes the interface declared
// by its registered setup. Callers must decode and validate the output.
func (c Compiler) Describe(ctx context.Context, module Module) ([]byte, error) {
	command, err := c.command()
	if err != nil {
		return nil, err
	}
	modfile, err := module.modfile(ctx, command)
	if err != nil {
		return nil, err
	}
	output, err := subprocess.Output(ctx, subprocess.Spec{Operation: "describe native device", Executable: command.executable,
		Arguments: append(append([]string{"run"}, modfile...), "-buildvcs=false", "-trimpath", "."),
		Directory: module.Source, Environment: command.environment, CaptureOutput: true})
	if err != nil {
		return nil, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "native device interface cannot be generated", Fields: []diagnostic.Field{{Label: "source directory", Value: module.Source}},
			Hint: "make main call native.WriteDescriptor(os.Stdout) and fix any reported setup error", Cause: err}
	}
	return output, nil
}

// modfile makes the module copy require the SDK from Module.SDK and returns
// the go command flags that let it complete the copy's go.sum.
func (m Module) modfile(ctx context.Context, command goCommand) ([]string, error) {
	err := subprocess.Run(ctx, subprocess.Spec{Operation: "select device SDK", Executable: command.executable,
		Arguments: []string{"mod", "edit", "-require=" + SDKModule + "@v0.0.0", "-replace=" + SDKModule + "=" + m.SDK},
		Directory: m.Root, Environment: command.environment, CaptureOutput: true})
	if err != nil {
		return nil, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "device module cannot use the vmctl device SDK", Fields: []diagnostic.Field{{Label: "source directory", Value: m.Source}}, Cause: err}
	}
	return []string{"-mod=mod"}, nil
}

// environmentInputs are the go env values that change compiled output.
var environmentInputs = []string{"GOVERSION", "GOOS", "GOARCH", "GOAMD64", "GOARM64", "GOEXPERIMENT", "GOFLAGS", "CGO_ENABLED", "CC", "CXX", "CGO_CFLAGS", "CGO_CPPFLAGS", "CGO_CXXFLAGS", "CGO_LDFLAGS", "GOTOOLCHAIN"}

// Toolchain reports the toolchain settings and build flags that determine a
// device build from source, using the same environment as Build.
func (c Compiler) Toolchain(ctx context.Context, source string) (map[string]string, error) {
	command, err := c.command()
	if err != nil {
		return nil, err
	}
	settings, err := subprocess.Output(ctx, subprocess.Spec{Operation: "read native device toolchain settings", Executable: command.executable,
		Arguments: append([]string{"env", "-json"}, environmentInputs...), Directory: source, Environment: command.environment, CaptureOutput: true})
	failure := func(err error) error {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "native device toolchain cannot be inspected", Fields: []diagnostic.Field{{Label: "source directory", Value: source}},
			Hint: "run '" + setupHint + "' to install Go, then retry", Cause: err}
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

// Version reports the release of a go executable without switching toolchains.
func Version(ctx context.Context, executable string) (string, error) {
	output, err := subprocess.Output(ctx, subprocess.Spec{Operation: "read Go toolchain version", Executable: executable,
		Arguments: []string{"env", "GOVERSION"}, Environment: []string{"GOTOOLCHAIN=local"}, CaptureOutput: true})
	if err != nil {
		return "", &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "Go toolchain version cannot be read", Fields: []diagnostic.Field{{Label: "executable", Value: executable}}, Cause: err}
	}
	return strings.TrimSpace(string(output)), nil
}
