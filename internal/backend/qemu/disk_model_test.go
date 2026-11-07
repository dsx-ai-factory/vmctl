// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package qemu

import (
	"testing"

	"github.com/NVIDIA/vmctl/internal/backend"
	"github.com/NVIDIA/vmctl/internal/domain"
)

func TestDiskModelReachesLaunchAndKeepsRootIdentity(t *testing.T) {
	request := startRequest(domain.Machine{ID: "dpu", Name: "dpu", Arch: "aarch64", DiskPath: "/managed/disk.qcow2", DiskModel: "nvme"}, domain.NetworkAttachment{}, backend.StartOptions{})
	if request.DiskModel != "nvme" || request.DiskPath != "/managed/disk.qcow2" || request.ID != "dpu" {
		t.Fatalf("NVMe launch request lost managed root identity: %#v", request)
	}
}
