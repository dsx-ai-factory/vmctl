// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import "github.com/nvidia-dev/vmctl/devices/mlx5/internal/usage"

type stcUse struct {
	entry *hwsEntry
	slot  int
}
type stcTarget struct {
	leaf   *hwsLeaf
	offset uint32
}

func (m *Model) trackSTC(e *hwsEntry) {
	if m.activeSTCUsage == nil {
		m.activeSTCUsage = usage.New[stcUse, stcTarget]()
	}
	for i, offset := range e.offsets {
		if e.used&(1<<i) != 0 {
			m.activeSTCUsage.Set(stcUse{e, i}, stcTarget{e.stc, offset})
		}
	}
}
func (m *Model) untrackSTC(e *hwsEntry) {
	if e == nil || m.activeSTCUsage == nil {
		return
	}
	for i := range e.offsets {
		m.activeSTCUsage.Remove(stcUse{e, i})
	}
}
