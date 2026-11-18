// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT
package qemu

import (
	"context"
	"github.com/NVIDIA/vmctl/internal/diagnostic"
	"github.com/NVIDIA/vmctl/internal/subprocess"
	"path/filepath"
	"runtime"
	"strings"
)

func (c *Live) ResolveMachineType(ctx context.Context, arch, requested, directory string) (string, error) {
	host := c.HostArchitecture
	if host == "" {
		host = runtime.GOARCH
	}
	name, isa, err := systemEmulator(arch, host)
	if err != nil {
		return "", err
	}
	if requested == "" {
		if isa == "aarch64" {
			requested = "virt"
		} else {
			requested = "q35"
		}
	}
	output := c.VersionOutput
	if output == nil {
		output = subprocess.Output
	}
	data, err := output(ctx, subprocess.Spec{Operation: "inspect QEMU machine types", Executable: filepath.Join(directory, "bin", name), Arguments: []string{"-machine", "help"}})
	if err != nil {
		return "", &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "QEMU machine types cannot be inspected", Cause: err}
	}
	return resolveMachineType(requested, string(data))
}

func resolveMachineType(requested, listing string) (string, error) {
	name, options, hasOptions := strings.Cut(requested, ",")
	for _, line := range strings.Split(listing, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 || fields[0] != name {
			continue
		}
		resolved := name
		if _, alias, ok := strings.Cut(line, "(alias of "); ok {
			resolved, _, _ = strings.Cut(alias, ")")
		}
		if hasOptions {
			resolved += "," + options
		}
		return resolved, nil
	}
	return "", &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "QEMU machine type is unavailable", Fields: []diagnostic.Field{{Label: "machine type", Value: requested}}, Hint: "choose a machine type supported by the selected QEMU runtime"}
}
