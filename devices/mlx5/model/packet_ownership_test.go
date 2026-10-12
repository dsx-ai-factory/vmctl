// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"encoding/binary"
	"github.com/nvidia-dev/vmctl/pkg/device"
	"testing"
)

type holdingPacketSink struct{ frame []byte }

func (*holdingPacketSink) TryReceive() ([]byte, bool) { return nil, false }
func (*holdingPacketSink) TryTransmit([]byte) bool    { panic("owned path used borrowed send") }
func (s *holdingPacketSink) TransmitConsume(frame []byte) device.SendResult {
	s.frame = frame
	return device.SendQueued
}

func TestSwitchTransfersOwnedFrameThroughEdit(t *testing.T) {
	m, p, _ := benchSwitchFixture(1, 1, false, false)
	sink := &holdingPacketSink{}
	m.link = sink
	m.tables[1].entries[0].etherType = &etherTypeEdit{value: 0x86dd}
	owned := device.AcquirePacket(len(p.frame))
	copy(owned, p.frame)
	address := &owned[0]
	if !m.enqueueSwitchConsume(p.source, 0, owned) {
		t.Fatal("enqueue failed")
	}
	if _, err := (packetWork{model: m, kind: workSwitch}).run(); err != nil {
		t.Fatal(err)
	}
	if len(sink.frame) == 0 || &sink.frame[0] != address {
		t.Fatal("packet was copied instead of transferred")
	}
	if binary.BigEndian.Uint16(sink.frame[12:14]) != 0x86dd {
		t.Fatal("edit missing")
	}
	want := bytes.Clone(sink.frame)
	// A prematurely released packet would be acquired and poisoned here while
	// the asynchronous writer still owns it. Hold every candidate simultaneously.
	held := make([][]byte, 600)
	for i := range held {
		held[i] = device.AcquirePacket(len(want))
		for j := range held[i] {
			held[i][j] = 0xa5
		}
	}
	if !bytes.Equal(want, sink.frame) {
		t.Fatal("output storage was released before writer completion")
	}
	for _, b := range held {
		device.ReleasePacketConsume(b)
	}
	device.ReleasePacketConsume(sink.frame)
}

func TestBorrowedSwitchStillPreservesInput(t *testing.T) {
	m, p, _ := benchSwitchFixture(1, 1, false, false)
	m.tables[1].entries[0].etherType = &etherTypeEdit{value: 0x86dd}
	want := bytes.Clone(p.frame)
	if _, err := m.forwardSwitch(p); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(p.frame, want) {
		t.Fatal("borrowed input was modified")
	}
}

func TestSwitchConsumeRejectAndDrop(t *testing.T) {
	for _, full := range []bool{false, true} {
		m, p, _ := benchSwitchFixture(1, 1, false, false)
		if full {
			m.switchDepth = 1024
		} else {
			m.tables[1].entries[0].action = 2
		}
		owned := device.AcquirePacket(len(p.frame))
		copy(owned, p.frame)
		admitted := m.enqueueSwitchConsume(p.source, 0, owned)
		if full {
			if admitted {
				t.Fatal("full queue accepted packet")
			}
			continue
		}
		if _, err := (packetWork{model: m, kind: workSwitch}).run(); err != nil {
			t.Fatal(err)
		}
		if m.switchDepth != 0 {
			t.Fatal("drop retained packet")
		}
	}
}

func TestSwitchConsumeEncapsulationUsesHeadroom(t *testing.T) {
	m, p, _ := benchSwitchFixture(1, 1, false, false)
	sink := &holdingPacketSink{}
	m.link = sink
	header := make([]byte, 50)
	binary.BigEndian.PutUint16(header[12:], 0x800)
	header[14] = 0x45
	header[23] = 17
	header[42] = 8
	m.tables[1].entries[0].headerInsert = &headerInsertEdit{argument: &hwsLeaf{argData: header}}
	owned := device.AcquirePacket(len(p.frame))
	copy(owned, p.frame)
	address := &owned[0]
	if !m.enqueueSwitchConsume(p.source, 0, owned) {
		t.Fatal("enqueue")
	}
	if _, err := (packetWork{model: m, kind: workSwitch}).run(); err != nil {
		t.Fatal(err)
	}
	if len(sink.frame) != len(p.frame)+50 || &sink.frame[0] != address {
		t.Fatal("encapsulation failed to reuse owned capacity")
	}
	if !bytes.Equal(sink.frame[50:], p.frame) {
		t.Fatal("inner frame corrupted")
	}
	device.ReleasePacketConsume(sink.frame)
}

func TestConsumedQueueStorageReusesAfterDrain(t *testing.T) {
	m, p, _ := benchSwitchFixture(1, 1, false, false)
	var first *switchFlowQueue
	for i := 0; i < 20; i++ {
		owned := device.AcquirePacket(len(p.frame))
		copy(owned, p.frame)
		m.enqueueSwitchConsume(p.source, 0, owned)
		q := m.switchFlows[flowKeyFor(p.frame)]
		if i == 0 {
			first = q
		} else if q != first {
			t.Fatal("drained flow allocated a new queue")
		}
		if _, err := (packetWork{model: m, kind: workSwitch}).run(); err != nil {
			t.Fatal(err)
		}
	}
}
