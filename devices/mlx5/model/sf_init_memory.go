// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import "github.com/nvidia-dev/vmctl/internal/diagnostic"

// SFInitSegment contains the changing/nonzero dwords in the first 4 KiB of
// an SF initialization segment, expressed as little-endian BAR read values.
// The uptime clock is on the next page and is deliberately not mirrored.
type SFInitSegment struct{ Revision, CommandHigh, CommandLow, Initializing uint32 }

// ObserveSFInitSegments installs one synchronous observer after DeclareSFs.
// It initially publishes all slots, including inaccessible zero-filled slots.
// Updates occur on the serialized model callback path, before lifecycle events
// are delivered to the guest. The observer must not reenter the model.
func (m *Model) ObserveSFInitSegments(observer func(int, SFInitSegment)) error {
	if !m.sfSupported || observer == nil || m.sfInitObserver != nil {
		return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "mlx5 SF initialization memory requires one observer on a declared PF"}
	}
	m.sfInitObserver = observer
	for index := range m.sfs {
		m.publishSFInitSegment(index)
	}
	return nil
}

func (m *Model) publishSFInitSegment(index int) {
	if m.sfInitObserver == nil {
		return
	}
	var segment SFInitSegment
	sf := &m.sfs[index]
	if sf.model != nil && sf.state >= sfActive {
		child := sf.model
		segment = SFInitSegment{uint32(child.Read(4, 4) & 0xffffffff), uint32(child.Read(commandAddressHigh, 4) & 0xffffffff), uint32(child.Read(commandAddressLow, 4) & 0xffffffff), uint32(child.Read(0x1fc, 4) & 0xffffffff)}
	}
	m.sfInitObserver(index, segment)
}

func (m *Model) publishOwnSFInitSegment() {
	if m.parent != nil && m.sf != nil {
		m.parent.publishSFInitSegment(int(m.function - SFBaseID))
	}
}
