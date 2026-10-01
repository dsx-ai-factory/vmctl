// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package management

import (
	"context"
	"encoding/binary"
	"github.com/nvidia-dev/vmctl/devices/mlx5/control"
	"testing"
)

// MFT uses MGIR, not HCA num_ports, to enumerate LINK_TYPE_P1/P2.
func TestMGIRAdvertisesBothPhysicalPorts(t *testing.T) {
	data := make([]byte, 160)
	status, err := access(context.Background(), nil, control.DPU, 0x9020, false, data)
	if err != nil {
		t.Fatal(err)
	}
	if status != 0 || (binary.BigEndian.Uint32(data[4:])>>16)&0xfff != 2 {
		t.Fatalf("MGIR status=%d hardware=%x", status, data[:16])
	}
}
