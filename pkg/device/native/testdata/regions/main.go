// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"log"

	"github.com/nvidia-dev/vmctl/pkg/device"
	"github.com/nvidia-dev/vmctl/pkg/device/native"
)

type model struct{ values [2][2]uint64 }

func (m *model) Read(region uint32, offset uint64, size uint32) uint64 {
	if region >= 2 || offset >= 16 || offset%8 != 0 || size != 8 {
		return 0
	}
	return m.values[region][offset/8]
}

func (m *model) Write(region uint32, offset, value uint64, size uint32) {
	if region < 2 && offset < 16 && offset%8 == 0 && size == 8 {
		m.values[region][offset/8] = value
	}
}

func (m *model) Reset()    { m.values = [2][2]uint64{} }
func (m *model) IRQ() bool { return m.values != [2][2]uint64{} }

func factory(port string, _ device.Host, peers device.Peers, _ device.VMD) (device.Model, error) {
	if port != "test" || len(peers.List()) != 0 {
		return nil, fmt.Errorf("unexpected attachment")
	}
	return &model{}, nil
}

func init() {
	if err := native.Register(factory); err != nil {
		log.Fatal(err)
	}
}

func main() {}
