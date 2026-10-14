// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"github.com/nvidia-dev/vmctl/pkg/device"
	"testing"
)

// Exercise queue admission, flow lifetime, steering and delivery, not just lookup.
func BenchmarkSwitchPipeline(b *testing.B) {
	m, p, sink := benchSwitchFixture(4, 4, false, true)
	frame := append([]byte(nil), p.frame...)
	b.ReportAllocs()
	for b.Loop() {
		incoming := device.AcquirePacket(len(frame))
		copy(incoming, frame)
		if !m.enqueueSwitchConsume(p.source, 0, incoming) {
			b.Fatal("admission failed")
		}
		if _, err := (packetWork{model: m, kind: workSwitch}).run(); err != nil {
			b.Fatal(err)
		}
	}
	if sink.packets != uint64(b.N) {
		b.Fatalf("deliveries %d != %d", sink.packets, b.N)
	}
}
