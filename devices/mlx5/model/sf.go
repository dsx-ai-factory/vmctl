// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/binary"
	"github.com/nvidia-dev/vmctl/pkg/device"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
)

const (
	// The board profile exposes 63 functions in a power-of-two PCI aperture.
	MaxSFs       = 63
	SFBaseID     = 0x8000
	SFBARSize    = 64 * BARSize
	opAllocSF    = 0x113
	opDeallocSF  = 0x114
	opQueryVHCA  = 0xb0d
	opModifyVHCA = 0xb0e
	sfInvalid    = 0
	sfAllocated  = 1
	sfActive     = 2
	sfInUse      = 3
	sfTeardown   = 4
)

// An SF shares its parent's PCI DMA domain and MSI-X table, but owns its
// command queue, UAR window and every firmware resource. The PF alone controls
// allocation and activation. These are volatile HCA resources, like queues;
// OS configuration recreates them after a device reset.
type subfunction struct {
	model   *Model
	state   byte
	armed   bool
	changed bool
	number  uint32
}

// DeclareSFs reserves the BAR2 windows before the DPU PF is initialized.
func (m *Model) DeclareSFs() error {
	if m.parent != nil || m.enabled || m.sfSupported {
		return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "mlx5 SF windows require one declaration on an uninitialized PF"}
	}
	m.sfSupported = true
	m.caps = m.maximumCaps()
	return nil
}

func (m *Model) sfFor(function uint16) *subfunction {
	if !m.sfSupported || function < SFBaseID || function >= SFBaseID+MaxSFs {
		return nil
	}
	return &m.sfs[function-SFBaseID]
}

func (m *Model) ReadSF(offset uint64, size uint32) uint64 {
	if offset >= MaxSFs*BARSize {
		return 0
	}
	sf := &m.sfs[offset/BARSize]
	if sf.model == nil || sf.state < sfActive {
		return 0
	}
	return sf.model.Read(offset%BARSize, size)
}

func (m *Model) WriteSF(offset, value uint64, size uint32) error {
	if offset >= MaxSFs*BARSize {
		return nil
	}
	sf := &m.sfs[offset/BARSize]
	if sf.model == nil || sf.state < sfActive {
		return nil
	}
	return sf.model.Write(offset%BARSize, value, size)
}

func (m *Model) sfCommand(op uint16, in, out []byte) error {
	inSize, outSize := 16, 16
	if op == opModifyVHCA {
		inSize = 32
	}
	if op == opQueryVHCA {
		outSize = 32
	}
	if len(in) != inSize {
		m.resourceFailure(out, 0x50)
		return nil
	}
	if len(out) < outSize {
		m.resourceFailure(out, 0x51)
		return nil
	}
	if !m.sfSupported || m.switchID == 0 {
		m.resourceFailure(out, 2)
		return nil
	}
	if !m.initialized {
		m.resourceFailure(out, 4)
		return nil
	}
	function := binary.BigEndian.Uint16(in[10:12])
	sf := m.sfFor(function)
	if sf == nil || !allZero(in[2:10]) {
		m.resourceFailure(out, 3)
		return nil
	}
	switch op {
	case opAllocSF:
		if !allZero(in[12:]) {
			m.resourceFailure(out, 3)
			return nil
		}
		if sf.state != sfInvalid {
			m.resourceFailure(out, 4)
			return nil
		}
		child, err := New(m.memory)
		if err != nil {
			return err
		}
		child.parent, child.function, child.sf = m, function, sf
		// Keep SF defaults outside the host PF/VF low-byte range. Allocation
		// slots have consecutive, repeatable addresses; resets retain any MAC
		// subsequently programmed through MODIFY_NIC_VPORT_CONTEXT.
		mac := m.port.mac
		carry := uint32(function)
		for i := len(mac) - 1; i > 0; i-- {
			carry += uint32(mac[i])
			mac[i] = byte(carry & 0xff)
			carry >>= 8
		}
		mac[0] = (mac[0] | 2) & 0xfe
		child.SetMAC(mac)
		child.SetStatistics(m.statistics)
		child.link = &sfPacketLink{parent: m, function: function, stats: child.stats}
		child.CaptureAttachment = m.CaptureAttachment
		child.Trace = m.Trace
		child.ResourceTrace = m.ResourceTrace
		child.ResourceTraceAll = m.ResourceTraceAll
		child.resetResources()
		sf.model = child
		return m.setSFState(function, sfAllocated)
	case opDeallocSF:
		if m.stcReferencesVport(function) {
			m.resourceFailure(out, 6)
			return nil
		}
		for _, table := range m.tables {
			if table.kind == 3 && table.vport == function {
				m.resourceFailure(out, 6)
				return nil
			}
		}
		if !allZero(in[12:]) {
			m.resourceFailure(out, 3)
			return nil
		}
		if sf.state != sfAllocated {
			m.resourceFailure(out, 4)
			return nil
		}
		sf.model.Reset()
		sf.model, sf.number = nil, 0
		return m.setSFState(function, sfInvalid)
	case opQueryVHCA:
		if !allZero(in[12:]) {
			m.resourceFailure(out, 3)
			return nil
		}
		if sf.armed {
			out[16] = 0x80
		}
		out[17] = sf.state
		binary.BigEndian.PutUint32(out[20:24], sf.number)
		sf.changed = false
	case opModifyVHCA:
		fields := binary.BigEndian.Uint32(in[12:16])
		if fields == 0 || fields&^uint32(3) != 0 || in[16]&0x7f != 0 || !allZero(in[17:20]) || !allZero(in[24:]) {
			m.resourceFailure(out, 3)
			return nil
		}
		if fields&2 != 0 {
			if sf.state != sfAllocated {
				m.resourceFailure(out, 4)
				return nil
			}
			number := binary.BigEndian.Uint32(in[20:24])
			for i := range m.sfs {
				other := &m.sfs[i]
				if other != sf && other.state != sfInvalid && other.number == number {
					m.resourceFailure(out, 3)
					return nil
				}
			}
			sf.number = number
		}
		if fields&1 != 0 {
			sf.armed = in[16]&0x80 != 0
			return m.notifySFState(function)
		}
	}
	return nil
}

func (m *Model) setSFState(function uint16, state byte) error {
	sf := m.sfFor(function)
	if sf.state == state {
		return nil
	}
	sf.state = state
	m.publishSFInitSegment(int(function - SFBaseID))
	sf.changed = true
	if state == sfAllocated || state == sfInvalid {
		// A recycled function must never receive packets queued for its previous
		// driver, while other functions retain their queued traffic.
		m.discardSFPackets(function)
		if sf.model != nil {
			for _, frame := range sf.model.link.(*sfPacketLink).rx {
				device.ReleasePacketConsume(frame)
			}
			sf.model.link.(*sfPacketLink).rx = nil
			sf.model.stats.Queue(0)
		}
	}
	return m.notifySFState(function)
}

func (m *Model) notifySFState(function uint16) error {
	sf := m.sfFor(function)
	// Latch transitions while disarmed: Linux queries the state and then
	// rearms in a separate command, so a transition can occur between them.
	if !sf.armed || !sf.changed {
		return nil
	}
	var data [32]byte
	binary.BigEndian.PutUint16(data[2:4], function)
	if err := m.postEvent(0xf, data); err != nil {
		return err
	}
	sf.armed = false
	sf.changed = false
	return nil
}

func (m *Model) enableSF(function uint16, enable bool, out []byte) error {
	sf := m.sfFor(function)
	if sf == nil || sf.model == nil {
		m.resourceFailure(out, 3)
		return nil
	}
	if !m.initialized {
		m.resourceFailure(out, 4)
		return nil
	}
	if enable {
		if sf.state != sfAllocated {
			m.resourceFailure(out, 4)
			return nil
		}
		return m.setSFState(function, sfActive)
	}
	switch sf.state {
	case sfActive:
		sf.model.Reset()
		return m.setSFState(function, sfAllocated)
	case sfInUse:
		return m.setSFState(function, sfTeardown)
	default:
		m.resourceFailure(out, 4)
		return nil
	}
}
