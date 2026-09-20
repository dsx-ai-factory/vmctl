// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"log"

	"github.com/nvidia-dev/vmctl/devices/simple/model"
	"github.com/nvidia-dev/vmctl/pkg/device"
	"github.com/nvidia-dev/vmctl/pkg/device/native"
)

// The fixture reuses the simple doorbell and exposes connected-peer count at
// offset 0x10 so the probe can wait for the complete membership before sending.
type membership struct {
	device.Model
	peers device.Peers
}

func (m *membership) Read(offset uint64, size uint32) uint64 {
	if offset == 0x10 && size == 8 {
		var count uint64
		for _, peer := range m.peers.List() {
			if peer.Connected {
				count++
			}
		}
		return count
	}
	return m.Model.Read(offset, size)
}

func init() {
	if err := native.Register(func(port string, peers device.Peers) (device.Model, error) {
		doorbell, err := model.New(port, peers)
		if err != nil {
			return nil, err
		}
		return &membership{Model: doorbell, peers: peers}, nil
	}); err != nil {
		log.Fatal(err)
	}
}

func main() {}
