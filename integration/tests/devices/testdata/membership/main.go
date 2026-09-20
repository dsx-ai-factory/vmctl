// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"log"

	"github.com/nvidia-dev/vmctl/devices/simple/model"
	"github.com/nvidia-dev/vmctl/pkg/device"
	"github.com/nvidia-dev/vmctl/pkg/device/native"
)

// The fixture reuses the simple doorbell and exposes connected-peer count at
// offset 0x10 so the probe can wait for the complete membership before sending.
// Doorbells use the last BAR; scratch registers in every BAR test routing.
type membership struct {
	device.Model
	peers   device.Peers
	sizes   []uint64
	scratch [6][2]uint64
}

func (m *membership) Read(bar uint32, offset uint64, size uint32) uint64 {
	if int(bar) >= len(m.sizes) || size != 8 {
		return 0
	}
	if offset == 0x20 {
		return m.scratch[bar][0]
	}
	if offset == m.sizes[bar]-8 {
		return m.scratch[bar][1]
	}
	if int(bar) != len(m.sizes)-1 {
		return 0
	}
	if offset == 0x10 {
		var count uint64
		for _, peer := range m.peers.List() {
			if peer.Connected {
				count++
			}
		}
		return count
	}
	return m.Model.Read(0, offset, size)
}

func (m *membership) Write(bar uint32, offset, value uint64, size uint32) {
	if int(bar) >= len(m.sizes) || size != 8 {
		return
	}
	switch offset {
	case 0x20:
		m.scratch[bar][0] = value
	case m.sizes[bar] - 8:
		m.scratch[bar][1] = value
	default:
		if int(bar) == len(m.sizes)-1 {
			m.Model.Write(0, offset, value, size)
		}
	}
}

func (m *membership) Reset() {
	m.scratch = [6][2]uint64{}
	m.Model.Reset()
}

func init() {
	if err := native.Register(func(port string, peers device.Peers, vmd device.VMD) (device.Model, error) {
		doorbell, err := model.New(port, peers, vmd)
		if err != nil {
			return nil, err
		}
		var sizes []uint64
		switch port {
		case "host":
			sizes = []uint64{4096}
		case "dpu":
			sizes = []uint64{8192, 4096}
		case "server":
			sizes = []uint64{4096, 8192, 16384, 32768, 65536, 131072}
		default:
			return nil, fmt.Errorf("unknown fixture port %q", port)
		}
		return &membership{Model: doorbell, peers: peers, sizes: sizes}, nil
	}); err != nil {
		log.Fatal(err)
	}
}

func main() {}
