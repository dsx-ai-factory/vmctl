// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"log"

	"github.com/nvidia-dev/vmctl/pkg/device"
	"github.com/nvidia-dev/vmctl/pkg/device/native"
)

type model struct{ values [6]uint64 }

func (m *model) Read(bar uint32, _ uint64, _ uint32) uint64 {
	if bar >= uint32(len(m.values)) {
		return 0
	}
	return m.values[bar]
}
func (m *model) Write(bar uint32, _, value uint64, _ uint32) {
	if bar < uint32(len(m.values)) {
		m.values[bar] = value
	}
}
func (m *model) Reset() { m.values = [6]uint64{} }
func (m *model) IRQ() bool {
	for _, value := range m.values {
		if value != 0 {
			return true
		}
	}
	return false
}

func factory(port string, _ device.Host, peers device.Peers, vmd device.VMD) (device.Model, error) {
	if port != "test" || len(peers.List()) != 0 {
		return nil, fmt.Errorf("unexpected attachment")
	}
	if peers.TrySend("unknown", []byte{1}) != device.SendUnauthorized {
		return nil, fmt.Errorf("unauthorized destination accepted")
	}
	return &model{}, nil
}

func init() {
	if err := native.Register(factory); err != nil {
		log.Fatal(err)
	}
}
func main() {}
