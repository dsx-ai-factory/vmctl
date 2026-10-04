// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package firmware

import (
	"github.com/nvidia-dev/vmctl/devices/mlx5/control"
	"github.com/nvidia-dev/vmctl/devices/mlx5/internal/testfs"
	"github.com/nvidia-dev/vmctl/devices/mlx5/packet"
	"testing"
)

func TestFactoryMACPropagatesAcrossReconfiguration(t *testing.T) {
	fs := testfs.New(t)
	network := testNetwork()
	mac := [6]byte{2, 0, 0, 1, 0, 2}
	for _, configured := range [][6]byte{mac, {}, {2, 0, 0, 2, 0, 2}} {
		a := &Authority{FactoryMAC: configured}
		if err := a.Start(fs, packet.NewRouter(network["server"])); err != nil {
			t.Fatal(err)
		}
		if configured != ([6]byte{}) {
			mac = configured
		}
		host := NewClient(packet.NewRouter(network["host"]).Configuration(), true)
		dpu := NewClient(packet.NewRouter(network["dpu"]).Configuration(), false)
		var h, d *control.Configuration
		until(t, func() bool { var hr, dr bool; h, hr = host.Poll(); d, dr = dpu.Poll(); return hr && dr })
		if h.MAC(0) != mac || d.MAC(0) != mac {
			t.Fatalf("client identities: %x %x", h.MAC(0), d.MAC(0))
		}
		if a.Read(Generation, 8) == 0 || a.Read(FactoryMAC, 8) != macWord(mac) {
			t.Fatal("BAR factory MAC missing")
		}
		if err := a.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func macWord(mac [6]byte) uint64 {
	var word uint64
	for i, b := range mac {
		word |= uint64(b) << (i * 8)
	}
	return word
}
