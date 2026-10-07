// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mlx5

import (
	"github.com/nvidia-dev/vmctl/devices/mlx5/model"
	"github.com/nvidia-dev/vmctl/pkg/device/native"
)

func declareSFReadMemory(s *native.Setup, m *model.Model) error {
	var slots [model.MaxSFs][4]*native.BARRegister32
	for index := range slots {
		memory, err := s.BARReadMemory(2, uint64(index)*model.BARSize, 4096)
		if err != nil {
			return err
		}
		for field, offset := range []uint64{4, 0x10, 0x14, 0x1fc} {
			register, err := memory.Register32(offset, 0)
			if err != nil {
				return err
			}
			slots[index][field] = register
		}
	}
	return m.ObserveSFInitSegments(func(index int, segment model.SFInitSegment) {
		for field, value := range [4]uint32{segment.Revision, segment.CommandHigh, segment.CommandLow, segment.Initializing} {
			slots[index][field].Store(value)
		}
	})
}
