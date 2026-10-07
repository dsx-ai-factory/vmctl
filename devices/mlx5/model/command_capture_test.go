// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"encoding/binary"
	"github.com/nvidia-dev/vmctl/devices/mlx5/internal/commandcapture"
	"testing"
)

func TestDispatchCapture(t *testing.T) {
	c, err := commandcapture.Start()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Stop()
	m := &Model{CaptureAttachment: "test-dpu"}
	input, output := make([]byte, 512), make([]byte, 512)
	binary.BigEndian.PutUint16(input, 0xffff)
	input[400] = 0xab
	if err := m.dispatch(input, output); err != nil {
		t.Fatal(err)
	}
	s := c.Stop()
	if len(s.Records) != 1 {
		t.Fatalf("records=%d", len(s.Records))
	}
	r := s.Records[0]
	if r.Attachment != "test-dpu" || r.Request[400] != 0xab || len(r.Response) != 512 || !r.Completed || r.Response[0] != output[0] {
		t.Fatalf("bad capture: %+v", r)
	}
}
