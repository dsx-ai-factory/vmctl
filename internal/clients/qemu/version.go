// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package qemu

import (
	"context"
	"errors"
	"regexp"
	"runtime"
	"time"

	"github.com/nvidia-dev/vmctl/internal/architecture"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/subprocess"
)

var emulatorVersion = regexp.MustCompile(`^QEMU emulator version ([0-9]+\.[0-9]+\.[0-9]+(?:-[0-9A-Za-z.-]+)?(?:\+[0-9A-Za-z.-]+)?)(?:\s|$)`)

func systemEmulator(requested, host string) (string, string, error) {
	isa, err := architecture.Resolve(requested, host)
	if err != nil {
		return "", "", err
	}
	return "qemu-system-" + isa, isa, nil
}

// Version inspects the same system emulator selected by the launch command,
// using the daemon's executable search path. It never starts a guest.
func (c *Live) Version(ctx context.Context, guestArchitecture string) (string, error) {
	host := c.HostArchitecture
	if host == "" {
		host = runtime.GOARCH
	}
	return readVersion(ctx, guestArchitecture, host, subprocess.Output)
}

func readVersion(ctx context.Context, guest, host string, output func(context.Context, subprocess.Spec) ([]byte, error)) (string, error) {
	executable, _, err := systemEmulator(guest, host)
	if err != nil {
		return "", &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "QEMU version cannot be selected for this architecture", Fields: []diagnostic.Field{{Label: "guest architecture", Value: guest}}, Cause: err}
	}
	probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	data, err := output(probeCtx, subprocess.Spec{Operation: "inspect QEMU version", Executable: executable, Arguments: []string{"--version"}, CaptureOutput: true})
	if err != nil {
		code := diagnostic.CodeUnavailable
		if errors.Is(err, context.DeadlineExceeded) {
			code = diagnostic.CodeTimeout
		}
		return "", &diagnostic.Error{Code: code, Summary: "QEMU version could not be read", Fields: []diagnostic.Field{{Label: "executable", Value: executable}}, Cause: err}
	}
	match := emulatorVersion.FindSubmatch(data)
	if match == nil {
		return "", &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "QEMU version output is not recognized", Fields: []diagnostic.Field{{Label: "executable", Value: executable}}, Hint: "use a QEMU executable that reports its version with '--version'"}
	}
	return string(match[1]), nil
}
