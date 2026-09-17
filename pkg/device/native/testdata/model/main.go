// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"log"

	"github.com/nvidia-dev/vmctl/pkg/device"
	"github.com/nvidia-dev/vmctl/pkg/device/native"
)

type model struct{ value uint64 }

func (m *model) Read(_ uint64, _ uint32) uint64  { return m.value }
func (m *model) Write(_, value uint64, _ uint32) { m.value = value }
func (m *model) Reset()                          { m.value = 0 }
func (m *model) IRQ() bool                       { return m.value != 0 }

func factory(port string, peers device.Peers) (device.Model, error) {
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
