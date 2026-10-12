// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package packet

import (
	"bytes"
	"testing"

	"github.com/nvidia-dev/vmctl/pkg/device"
)

func TestEncodeReuseLengthsAndReservedBytes(t *testing.T) {
	scratch := bytes.Repeat([]byte{0xff}, 16+MaxFrame)
	base := &scratch[0]
	for _, size := range []int{MaxFrame, 14, 1514, 60} {
		frame := bytes.Repeat([]byte{byte(size)}, size)
		wire := encodeInto(scratch, 63, frame)
		if &wire[0] != base {
			t.Fatal("reallocated sufficient scratch")
		}
		fn, got, ok := decode(wire)
		if !ok || fn != 63 || !bytes.Equal(got, frame) {
			t.Fatalf("invalid encoding at length %d", size)
		}
		if len(wire) != size+16 {
			t.Fatalf("stale trailing bytes: %d", len(wire))
		}
		scratch = wire
	}
	for _, size := range []int{0, 13, MaxFrame + 1} {
		if encodeInto(scratch, 0, make([]byte, size)) != nil {
			t.Fatalf("accepted length %d", size)
		}
	}
	if encodeInto(scratch, 64, make([]byte, 60)) != nil {
		t.Fatal("accepted invalid function")
	}
}

func TestClientReusedWirePreservesAcceptedPackets(t *testing.T) {
	raw := &peers{members: []device.PeerInfo{{ID: "s", Port: "server"}}, result: device.SendQueued}
	c := NewClient(raw, 5)
	first := bytes.Repeat([]byte{0x11}, 1514)
	second := bytes.Repeat([]byte{0x22}, 60)
	if c.TransmitResult(first) != device.SendQueued {
		t.Fatal("first send failed")
	}
	saved := bytes.Clone(raw.tx[0].Data)
	clear(first)
	raw.result = device.SendFull
	if c.TransmitResult(second) != device.SendFull {
		t.Fatal("lost full outcome")
	}
	if c.TransmitResult([]byte{1}) != device.SendInvalid {
		t.Fatal("invalid frame accepted")
	}
	raw.result = device.SendQueued
	if c.TransmitResult(second) != device.SendQueued {
		t.Fatal("second send failed")
	}
	clear(second)
	if !bytes.Equal(raw.tx[0].Data, saved) {
		t.Fatal("reused storage corrupted accepted packet")
	}
	fn, got, valid := decode(raw.tx[1].Data)
	if !valid || fn != 5 || !bytes.Equal(got, bytes.Repeat([]byte{0x22}, 60)) {
		t.Fatal("second packet corrupt")
	}
}

// Copy synchronously like the Peers contract, without allocating in the sink.
type reuseSink struct{ data [16 + MaxFrame]byte }

func (p *reuseSink) List() []device.PeerInfo            { return []device.PeerInfo{{ID: "s", Port: "server"}} }
func (p *reuseSink) TryReceive() (device.Message, bool) { return device.Message{}, false }
func (p *reuseSink) TrySend(_ device.PeerID, b []byte) device.SendResult {
	copy(p.data[:], b)
	return device.SendQueued
}

func TestClientTransmitReusesEncodingStorage(t *testing.T) {
	c := NewClient(&reuseSink{}, 5)
	frame := make([]byte, 1514)
	c.TransmitResult(frame)
	if allocs := testing.AllocsPerRun(1000, func() { c.TransmitResult(frame) }); allocs != 0 {
		t.Fatalf("steady-state encoding allocates %g times per packet", allocs)
	}
}

func BenchmarkClientTransmitEncoding(b *testing.B) {
	c := NewClient(&reuseSink{}, 5)
	frame := make([]byte, 1514)
	c.TransmitResult(frame)
	b.ReportAllocs()
	b.SetBytes(int64(len(frame)))
	b.ResetTimer()
	for b.Loop() {
		c.TransmitResult(frame)
	}
}
