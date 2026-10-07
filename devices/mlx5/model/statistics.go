// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"github.com/nvidia-dev/vmctl/devices/mlx5/internal/limits"
	"strconv"

	"github.com/nvidia-dev/vmctl/devices/mlx5/internal/statistics"
)

// SetStatistics is called before attachment, or before publishing a new child
// function. HTTP snapshots read atomics, never the model or its guest memory.
func (m *Model) SetStatistics(c *statistics.Collection) {
	m.statistics = c
	name := "pf"
	if m.sf != nil {
		name = "sf/" + strconv.Itoa(int(m.function))
	} else if m.parent != nil {
		name = "vf/" + strconv.Itoa(int(m.function))
	}
	m.stats = c.Group(name)
	m.stats.Capacity(limits.SoftwareQueueDepth)
}
