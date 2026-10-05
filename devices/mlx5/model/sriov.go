// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"github.com/nvidia-dev/vmctl/devices/mlx5/internal/limits"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/pkg/device"
)

const MaxVFs = limits.MaxVFs

func (m *Model) DeclareVFs(count uint16) error {
	if count == 0 || count > MaxVFs || m.parent != nil || m.enabled || m.vfCount != 0 {
		return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "mlx5 PF requires one declaration of 1 through 32 VFs before initialization"}
	}
	m.vfCount, m.vfLimit = count, count
	return nil
}

// SetVFLimit is used only before the PF is enabled, after reset configuration resolves.
func (m *Model) SetVFLimit(count uint16) {
	if !m.enabled {
		m.vfLimit = min(count, m.vfCount)
	}
}

func (m *Model) NewVF(index uint16, memory device.Memory) (*Model, error) {
	if index >= m.vfLimit || !m.vfEnabled[index] || m.vfs[index] != nil {
		return nil, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "mlx5 VF must be enabled by its PF and not already attached"}
	}
	vf, err := New(memory)
	if err != nil {
		return nil, err
	}
	vf.parent, vf.function = m, index+1
	if m.hostFunctions != nil {
		vf.pendingHostPolicy = m.hostFunctions.policy[index+1] != 0
	}
	vf.SetStatistics(m.statistics)
	vf.resetResources()
	m.vfs[index] = vf
	m.hostFunctionsChanged()
	return vf, nil
}

func (m *Model) Close() {
	m.Reset()
	if m.parent != nil && m.sf == nil && m.parent.vfs[m.function-1] == m {
		m.parent.vfs[m.function-1] = nil
		m.parent.hostFunctionsChanged()
	}
}

func (m *Model) setVFEnabled(function uint16, enabled bool, out []byte) {
	if m.parent != nil || function > m.vfLimit || function == 0 {
		m.resourceFailure(out, 3)
		return
	}
	index := function - 1
	if !m.initialized || m.vfEnabled[index] == enabled {
		m.resourceFailure(out, 4)
		return
	}
	if !enabled && m.vfs[index] != nil {
		m.resourceFailure(out, 6)
		return
	}
	m.vfEnabled[index] = enabled
}
