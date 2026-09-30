// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package godevice

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// A comment-only edit must not change the library, or stacks would restart
// the device's guests for a rebuild that changes no code.
func TestBuildOutputDependsOnlyOnCompiledCode(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("native devices require Linux")
	}
	source := t.TempDir()
	write := func(name, data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(source, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	build := func() []byte {
		t.Helper()
		output := filepath.Join(t.TempDir(), "device.so")
		if err := Build(t.Context(), source, output); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(output)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	write("go.mod", "module example.com/device\n\ngo 1.24\n")
	// Like real devices, only the imported SDK package uses cgo. cgo derives
	// symbol names from the bytes of files that import "C", so any edit to
	// those files, including a comment, changes the library.
	if err := os.Mkdir(filepath.Join(source, "sdk"), 0700); err != nil {
		t.Fatal(err)
	}
	write("sdk/sdk.go", "package sdk\n\nimport \"C\"\n\nvar Value = 1\n\n//export VMDeviceValue\nfunc VMDeviceValue() C.int { return C.int(Value) }\n")
	program := "package main\n\nimport \"example.com/device/sdk\"\n\nfunc init() { sdk.Value = 1 }\n\nfunc main() {}\n"
	write("main.go", program)
	original := build()
	write("main.go", program+"// comment-only change\n")
	if !bytes.Equal(build(), original) {
		t.Fatal("a comment-only edit changed the compiled library")
	}
	write("main.go", strings.Replace(program, "sdk.Value = 1", "sdk.Value = 2", 1))
	if bytes.Equal(build(), original) {
		t.Fatal("a code change did not change the compiled library")
	}
}

// Cached packages are keyed by the toolchain settings, so changing how Build
// invokes the compiler must change them.
func TestToolchainIncludesBuildFlags(t *testing.T) {
	toolchain, err := Compiler{}.Toolchain(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if got, want := toolchain["vmctl:build-flags"], strings.Join(buildFlags, " "); got != want || !strings.Contains(got, "-ldflags=-buildid=") {
		t.Fatalf("build flags input=%q want %q", got, want)
	}
	if toolchain["GOVERSION"] == "" || toolchain["CGO_ENABLED"] != "1" {
		t.Fatalf("toolchain=%v", toolchain)
	}
}

// A resolved managed toolchain is used, and never switches toolchains.
func TestCompilerUsesManagedToolchainLocally(t *testing.T) {
	bin := t.TempDir()
	managed := filepath.Join(bin, "go")
	script := "#!/bin/sh\nprintf '{\"GOVERSION\":\"go1.99.0\",\"GOTOOLCHAIN\":\"%s\"}' \"$GOTOOLCHAIN\"\n"
	if err := os.WriteFile(managed, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	compiler := Compiler{Resolve: func() (string, error) { return managed, nil }}
	toolchain, err := compiler.Toolchain(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if toolchain["GOVERSION"] != "go1.99.0" || toolchain["GOTOOLCHAIN"] != "local" {
		t.Fatalf("toolchain = %v", toolchain)
	}
	unmanaged := Compiler{Resolve: func() (string, error) { return "", nil }}
	if toolchain, err := unmanaged.Toolchain(t.Context(), t.TempDir()); err != nil || toolchain["GOVERSION"] == "go1.99.0" {
		t.Fatalf("PATH fallback toolchain = %v, %v", toolchain, err)
	}
}
