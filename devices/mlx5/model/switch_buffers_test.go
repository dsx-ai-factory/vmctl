// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"bytes"
	"github.com/nvidia-dev/vmctl/devices/mlx5/internal/limits"
	"testing"
)

func TestSwitchBufferOwnershipAndConsumedRelease(t *testing.T) {
	m, _, uplink := packetFixture(t)
	m.sfSupported = true
	table, group := switchTestTable(t, m, 4)
	switchTestRule(t, m, table, group, 0, 0, 9, 0, 0xffff)
	frame := ethernetFrame()
	want := bytes.Clone(frame)
	if !m.enqueueSwitch(0, 9, frame) {
		t.Fatal("enqueue")
	}
	clear(frame)
	if err := m.HandleEvents(); err != nil {
		t.Fatal(err)
	}
	if m.switchDepth != 0 || len(m.switchBuffers) != 1 {
		t.Fatalf("consumed packet not reclaimed: %d %d", m.switchDepth, len(m.switchBuffers))
	}
	// Overwrite the reclaimed buffer. The delivered packet must own its bytes.
	reused := m.copySwitchFrame(bytes.Repeat([]byte{0xcc}, len(want)))
	if len(uplink.tx) != 1 || !bytes.Equal(uplink.tx[0], want) {
		t.Fatal("reusing switch storage corrupted output")
	}
	m.releaseSwitchFrame(reused)
	m.resetResources()
	if m.switchBuffers != nil || m.switchDepth != 0 {
		t.Fatal("reset retained packet storage")
	}
}

func TestSwitchBufferDiscardAndQueueBound(t *testing.T) {
	m, _, _ := packetFixture(t)
	frame := ethernetFrame()
	for range limits.SoftwareQueueDepth {
		if !m.enqueueSwitch(7, 0, frame) {
			t.Fatal("early full")
		}
	}
	if m.enqueueSwitch(7, 0, frame) || len(m.switchBuffers) != 0 {
		t.Fatal("full queue borrowed storage")
	}
	m.discardSFPackets(7)
	if m.switchDepth != 0 || len(m.switchBuffers) != limits.SoftwareQueueDepth {
		t.Fatal("discard failed to release buffers")
	}
	m.discardSFPackets(7)
	if len(m.switchBuffers) != limits.SoftwareQueueDepth {
		t.Fatal("double release")
	}
	m.releaseSwitchFrame(make([]byte, len(frame)))
	if len(m.switchBuffers) != limits.SoftwareQueueDepth {
		t.Fatal("unbounded cache")
	}
	if !m.enqueueSwitch(8, 0, frame) {
		t.Fatal("reuse after discard")
	}
	m.resetResources()
	if m.switchBuffers != nil || m.switchFlows != nil {
		t.Fatal("reset retains live or cached buffers")
	}
}

func TestSwitchBufferScratchReuse(t *testing.T) {
	m := &Model{}
	frame := make([]byte, 1514)
	recycle := func() { b := m.copySwitchFrame(frame); m.releaseSwitchFrame(b) }
	recycle()
	if a := testing.AllocsPerRun(1000, recycle); a != 0 {
		t.Fatalf("switch packet buffer allocates %g", a)
	}
	for _, size := range []int{limits.MaxFrame, 14, 1514} {
		frame := bytes.Repeat([]byte{byte(size)}, size)
		b := m.copySwitchFrame(frame)
		if !bytes.Equal(b, frame) {
			t.Fatal("wrong length or stale bytes")
		}
		m.releaseSwitchFrame(b)
	}
}

func TestSwitchBufferHairpinDiscardKeepsOtherPackets(t *testing.T) {
	m, _, _ := packetFixture(t)
	sq := &nicObject{hairpin: true}
	m.objects[resourceKey{0x904, 9}] = sq
	frame := ethernetFrame()
	for _, id := range []uint32{9, 10} {
		if !m.enqueueSwitchPacket(switchPacket{source: m.managerVport(), sqn: id, hairpinHops: 1, frame: frame}) {
			t.Fatal("enqueue")
		}
	}
	m.clearHairpin(0x904, 9, sq)
	if m.switchDepth != 1 || len(m.switchBuffers) != 1 {
		t.Fatal("hairpin discard released wrong packets")
	}
	scratch := m.copySwitchFrame(bytes.Repeat([]byte{0xcc}, len(frame)))
	pending := m.pendingSwitchPackets()
	if len(pending) != 1 || pending[0].sqn != 10 || !bytes.Equal(pending[0].frame, frame) {
		t.Fatal("discard reuse corrupted surviving packet")
	}
	m.releaseSwitchFrame(scratch)
}
