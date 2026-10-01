// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package main

/*
#include <stdint.h>
#include <string.h>
static void fill(void *data, size_t length) { memset(data, 0x5a, length); }
static int check(const void *data, size_t length) {
 const uint8_t *p = data;
 for (size_t i = 0; i < length; i++) if (p[i] != 0x5a) return 0;
 return 1;
}
*/
import "C"
import (
	"fmt"
	"github.com/nvidia-dev/vmctl/devices/mlx5/packet"
	"github.com/nvidia-dev/vmctl/pkg/device"
	"log"
	"unsafe"
)

type memory struct{}

func (memory) Read(_ uint64, b []byte) error {
	ptr := unsafe.Pointer(&b[0])
	C.fill(ptr, C.size_t(len(b)))
	return nil
}
func (memory) Write(_ uint64, b []byte) error {
	ptr := unsafe.Pointer(&b[0])
	if C.check(ptr, C.size_t(len(b))) != 1 {
		return fmt.Errorf("corrupt DMA payload")
	}
	return nil
}

type peers struct{ pending []byte }

func (*peers) List() []device.PeerInfo { return []device.PeerInfo{{ID: "host", Port: "host"}} }
func (p *peers) TrySend(_ device.PeerID, b []byte) device.SendResult {
	p.pending = append([]byte(nil), b...)
	return device.SendQueued
}
func (p *peers) TryReceive() (device.Message, bool) {
	if p.pending == nil {
		return device.Message{}, false
	}
	b := p.pending
	p.pending = nil
	return device.Message{From: "host", Data: b}, true
}
func run() error {
	b := packet.NewDMABAR(&peers{}, memory{})
	for _, w := range [][2]uint64{{packet.TXAddress, 0x1000}, {packet.RXAddress, 0x2000}, {packet.TXLength, 1500}, {packet.TXDestination, 1 << 16}, {packet.TXSubmit, 1}} {
		if err := b.WriteChecked(w[0], w[1], 8); err != nil {
			return err
		}
	}
	if b.Read(packet.TXResult, 8) != uint64(device.SendQueued) || b.Read(packet.RXLength, 8) != 1500 {
		return fmt.Errorf("packet transfer failed")
	}
	return b.WriteChecked(packet.RXFetch, 1, 8)
}
func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}
