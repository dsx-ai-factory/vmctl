// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package qemu

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/nvidia-dev/vmctl/internal/architecture"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/nativeqemu"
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

// Version inspects the emulator selected for native-device launches, preferring
// the managed installation over the daemon PATH. It never starts a guest.
func (c *Live) Version(ctx context.Context, guestArchitecture string) (string, error) {
	host := c.HostArchitecture
	if host == "" {
		host = runtime.GOARCH
	}
	return readVersionWithResolver(ctx, guestArchitecture, host, subprocess.Output, c.nativeExecutable)
}

func readVersion(ctx context.Context, guest, host string, output func(context.Context, subprocess.Spec) ([]byte, error)) (string, error) {
	return readVersionWithResolver(ctx, guest, host, output, func(name string) (string, error) { return name, nil })
}

func (c *Live) nativeExecutable(name string) (string, error) {
	if c.NativeExecutable != nil {
		return c.NativeExecutable(name)
	}
	return nativeqemu.Resolve(name)
}

func readVersionWithResolver(ctx context.Context, guest, host string, output func(context.Context, subprocess.Spec) ([]byte, error), resolve func(string) (string, error)) (string, error) {
	executable, _, err := systemEmulator(guest, host)
	if err != nil {
		return "", &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "QEMU version cannot be selected for this architecture", Fields: []diagnostic.Field{{Label: "guest architecture", Value: guest}}, Cause: err}
	}
	executable, err = resolve(executable)
	if err != nil {
		return "", err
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

func streamReconnect(version string) (string, error) {
	parts := strings.Split(version, ".")
	if len(parts) < 2 {
		return "", fmt.Errorf("invalid QEMU version %q", version)
	}
	major, err := strconv.Atoi(parts[0])
	if err != nil {
		return "", err
	}
	minor, err := strconv.Atoi(parts[1])
	if err != nil {
		return "", err
	}
	if major < 8 {
		return "", &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "QEMU is too old for managed passt networking", Fields: []diagnostic.Field{{Label: "installed version", Value: version}, {Label: "minimum version", Value: "8.0"}}, Hint: "upgrade QEMU to version 8.0 or newer"}
	}
	if major > 9 || major == 9 && minor >= 2 {
		return "reconnect-ms=1000", nil
	}
	return "reconnect=1", nil
}
