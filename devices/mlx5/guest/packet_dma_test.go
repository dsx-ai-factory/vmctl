// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package guest

import (
	"bytes"
	"fmt"
	"github.com/nvidia-dev/vmctl/devices/mlx5/packet"
	"github.com/nvidia-dev/vmctl/pkg/device"
)

type bulkTestMemory struct{ tx, rx []byte }

func (m *bulkTestMemory) Read(addr uint64, out []byte) error {
	if addr != 0x1000 || len(out) != len(m.tx) {
		return fmt.Errorf("unexpected DMA read: %#x/%d", addr, len(out))
	}
	copy(out, m.tx)
	return nil
}
func (m *bulkTestMemory) Write(addr uint64, in []byte) error {
	if addr != 0x2000 {
		return fmt.Errorf("unexpected DMA write: %#x", addr)
	}
	m.rx = bytes.Clone(in)
	return nil
}

type bulkTestRegisters struct {
	packetRegisters
	memory *bulkTestMemory
}

func (r *bulkTestRegisters) PacketBuffers() PacketBuffers { return r }
func (r *bulkTestRegisters) Read(off uint64) (uint64, error) {
	if off >= packet.RXData {
		return 0, fmt.Errorf("bulk path performed payload MMIO read at %#x", off)
	}
	return r.packetRegisters.Read(off)
}
func (r *bulkTestRegisters) Write(off, value uint64) error {
	if off >= packet.TXData {
		return fmt.Errorf("bulk path performed payload MMIO write at %#x", off)
	}
	return r.bar.WriteChecked(off, value, 8)
}
func (r *bulkTestRegisters) ReadPacket(frame []byte) error {
	if err := r.bar.WriteChecked(packet.RXFetch, 1, 8); err != nil {
		return err
	}
	if r.bar.Read(packet.RXResult, 8) != uint64(device.SendQueued) {
		return fmt.Errorf("DMA fetch failed")
	}
	copy(frame, r.memory.rx)
	return nil
}
func (r *bulkTestRegisters) WritePacket(frame []byte) error {
	r.memory.tx = bytes.Clone(frame)
	return nil
}
