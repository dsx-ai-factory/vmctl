// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mlx5

import (
	"github.com/nvidia-dev/vmctl/devices/mlx5/control"
	"github.com/nvidia-dev/vmctl/pkg/device/native"
)

func configuredFactoryMAC(s *native.Setup) ([6]byte, error) {
	value, configured := s.Parameter("mac")
	if !configured {
		return [6]byte{}, nil
	}
	return control.ParseFactoryMAC(value)
}
