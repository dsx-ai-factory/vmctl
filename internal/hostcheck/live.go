// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package hostcheck

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"

	"github.com/nvidia-dev/vmctl/internal/clients/passt"
)

type Live struct {
	lookPath         func(string) (string, error)
	HostArchitecture string
}

var _ Client = (*Live)(nil)

func NewLive() *Live { return &Live{lookPath: exec.LookPath, HostArchitecture: runtime.GOARCH} }

func (c *Live) Inspect() ([]Check, error) {
	lookup := c.lookPath
	if lookup == nil {
		lookup = exec.LookPath
	}
	requirements := requirementsForHost(c.HostArchitecture)
	checks := make([]Check, 0, len(requirements))
	for _, requirement := range requirements {
		path, err := lookup(requirement.Executable)
		if err != nil && !errors.Is(err, exec.ErrNotFound) && !errors.Is(err, os.ErrNotExist) {
			return checks, fmt.Errorf("locate %s: %w", requirement.Executable, err)
		}
		requirement.Available = err == nil
		if err == nil {
			requirement.Path = path
		}
		checks = append(checks, requirement)
	}
	return checks, nil
}

var baseRequirements = []Check{
	{Name: "qemu", Executable: "qemu-system-x86_64", Required: true},
	{Name: "qemu-arm64", Executable: "qemu-system-aarch64"},
	{Name: "qemu-img", Executable: "qemu-img", Required: true},
	{Name: "ssh", Executable: "ssh", Required: true},
	{Name: "scp", Executable: "scp", Required: true},
	{Name: "ip", Executable: "ip", Required: true},
	{Name: "unshare", Executable: "unshare", Required: true},
	{Name: "nsenter", Executable: "nsenter", Required: true},
	{Name: "systemctl", Executable: "systemctl", Required: true},
	{Name: "systemd-run", Executable: "systemd-run", Required: true},
	{Name: "passt", Executable: passt.Executable, Required: true},
	{Name: "wireguard", Executable: "wg", Required: true},
	{Name: "packer", Executable: "packer", Required: true},
	// Building native devices from source; published device packages need neither.
	{Name: "cc", Executable: "cc"},
	{Name: "go", Executable: "go"},
}

func requirementsForHost(hostArchitecture string) []Check {
	requirements := append([]Check(nil), baseRequirements...)
	switch hostArchitecture {
	case "aarch", "aarch64", "arm64":
		requirements[0].Required = false
		requirements[1].Required = true
	}
	return requirements
}
