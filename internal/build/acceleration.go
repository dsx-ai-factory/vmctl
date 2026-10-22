// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package build

import (
	"log"
	"runtime"

	"github.com/nvidia-dev/vmctl/internal/acceleration"
	"github.com/nvidia-dev/vmctl/internal/architecture"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
)

// accelerationVariables selects build settings without persisting host-specific
// CPU defaults in the resulting image's runtime metadata.
func (p Packer) accelerationVariables(requested string, variables map[string]string) error {
	host := p.HostArchitecture
	if host == "" {
		host = runtime.GOARCH
	}
	hostISA, err := architecture.Canonical(host)
	if err != nil {
		return buildArchitectureError(host, err)
	}
	// Recipes without local.vm_arch use Packer's x86_64 default.
	if requested == "" {
		requested = architecture.X86_64
	}
	guestISA, err := architecture.Resolve(requested, host)
	if err != nil {
		return buildArchitectureError(requested, err)
	}
	variables["vm_accelerator"] = "tcg"
	variables["vm_cpu_model"] = "qemu64"
	if guestISA == architecture.AArch64 {
		variables["vm_cpu_model"] = "cortex-a72"
	}
	if guestISA != hostISA {
		return nil
	}
	probe := p.KVMProbe
	if probe == nil {
		probe = acceleration.ProbeKVM
	}
	if err := probe(); err != nil {
		warn := p.Warn
		if warn == nil {
			warn = func(err error) {
				log.Printf("vm: warning: KVM is unavailable; using QEMU software emulation for image build: %v", err)
			}
		}
		warn(err)
		return nil
	}
	variables["vm_accelerator"] = "kvm"
	variables["vm_cpu_model"] = "host"
	return nil
}

func buildArchitectureError(value string, cause error) error {
	return &diagnostic.Error{
		Code: diagnostic.CodeInvalidInput, Summary: "image build architecture is unsupported",
		Fields: []diagnostic.Field{{Label: "architecture", Value: value}},
		Hint:   "use x86_64 or aarch64 image metadata on an amd64 or arm64 host", Cause: cause,
	}
}
