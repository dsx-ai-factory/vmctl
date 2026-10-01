// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package packet

import (
	"bytes"
	"errors"
	"github.com/nvidia-dev/vmctl/pkg/device"
	"testing"
)

type dmaMemory struct {
	tx, rx        []byte
	reads, writes int
	fault         error
}

func (m *dmaMemory) Read(addr uint64, out []byte) error {
	m.reads++
	if m.fault != nil {
		return m.fault
	}
	if addr != 0x10000 || len(out) > len(m.tx) {
		return errors.New("unmapped TX")
	}
	copy(out, m.tx)
	return nil
}
func (m *dmaMemory) Write(addr uint64, in []byte) error {
	m.writes++
	if m.fault != nil {
		return m.fault
	}
	if addr != 0x20000 {
		return errors.New("unmapped RX")
	}
	m.rx = bytes.Clone(in)
	return nil
}
func TestPacketDMAFailureRetryAndReset(t *testing.T) {
	frame := bytes.Repeat([]byte{0x5a}, 100)
	raw := &peers{members: []device.PeerInfo{{ID: "secondary", Port: "dpu-b"}}, result: device.SendQueued}
	memory := &dmaMemory{tx: frame}
	b := NewDMABAR(raw, memory)
	write := func(off, value uint64) {
		t.Helper()
		if err := b.WriteChecked(off, value, 8); err != nil {
			t.Fatal(err)
		}
	}
	if b.Read(Features, 8) != FeatureDMA|FeatureBatchRX|FeatureBatchTX || NewBAR(raw).Read(Features, 8) != 0 {
		t.Fatal("DMA negotiation")
	}
	write(TXAddress, 0x10000)
	write(RXAddress, 0x20000)
	write(TXDestination, 3<<16|7)
	write(TXLength, uint64(len(frame)))
	fault := errors.New("DMA fault")
	memory.fault = fault
	if err := b.WriteChecked(TXSubmit, 1, 8); !errors.Is(err, fault) {
		t.Fatalf("TX error lost: %v", err)
	}
	if len(raw.tx) != 0 || b.Read(TXResult, 8) != uint64(device.SendInvalid) {
		t.Fatal("failed TX reported acceptance")
	}
	memory.fault = nil
	write(TXSubmit, 1)
	if len(raw.tx) != 1 || raw.tx[0].From != "secondary" {
		t.Fatal("wrong destination")
	}
	fn, got, ok := decode(raw.tx[0].Data)
	if !ok || fn != 7 || !bytes.Equal(got, frame) {
		t.Fatal("DMA payload/tag changed")
	}
	raw.rx = []device.Message{{From: "secondary", Data: encode(7, frame)}}
	if b.Read(RXLength, 8) != uint64(len(frame)) || b.Read(RXOrigin, 8) != 3<<16|7 {
		t.Fatal("origin changed")
	}
	memory.fault = fault
	if err := b.WriteChecked(RXFetch, 1, 8); !errors.Is(err, fault) {
		t.Fatalf("RX error lost: %v", err)
	}
	if b.Read(RXResult, 8) != uint64(device.SendInvalid) || b.Read(RXLength, 8) == 0 {
		t.Fatal("failed RX consumed packet")
	}
	memory.fault = nil
	write(RXFetch, 1)
	if !bytes.Equal(memory.rx, frame) || b.Read(RXResult, 8) != uint64(device.SendQueued) {
		t.Fatal("RX retry failed")
	}
	if b.Read(RXLength, 8) == 0 {
		t.Fatal("DMA consumed frame before acknowledgement")
	}
	write(RXAck, 1)
	if b.Read(RXLength, 8) != 0 {
		t.Fatal("ack failed")
	}
	write(TXAddress, ^uint64(0)-10)
	before := memory.reads
	write(TXSubmit, 1)
	if memory.reads != before || b.Read(TXResult, 8) != uint64(device.SendInvalid) {
		t.Fatal("overflow address reached DMA")
	}
	b.Reset()
	if b.txAddress != 0 || b.rxAddress != 0 {
		t.Fatal("reset retained stale DMA pointers")
	}
}
