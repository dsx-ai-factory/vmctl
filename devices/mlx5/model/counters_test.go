// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/binary"
	"fmt"
	"testing"
)

// Requests use the upstream driver's byte layout rather than the model's field helpers.
func counterRegister(group, priority byte) []byte {
	in := make([]byte, 272)
	in[7] = 1
	binary.BigEndian.PutUint16(in[10:], 0x5008)
	in[17], in[19], in[23] = 1, group, priority
	return in
}

func TestDriverStatisticsQueries(t *testing.T) {
	m, _ := newTestModel(t)
	m.enabled, m.initialized = true, true
	for _, group := range []byte{0, 1, 2, 0x10, 0x12} {
		for priority := byte(0); priority < 8; priority++ {
			if group != 0x10 && priority != 0 {
				continue
			}
			t.Run(fmt.Sprintf("group-%x-priority-%d", group, priority), func(t *testing.T) {
				out := firmware(t, m, 0x805, counterRegister(group, priority), 272)
				if out[0] != 0 {
					t.Fatalf("PPCNT status=%x", out[0])
				}
				if out[17] != 1 || out[19] != group || out[23] != priority {
					t.Fatalf("selectors not preserved: %x", out[16:24])
				}
				if !allZero(out[24:]) {
					t.Fatal("idle device has nonzero counters")
				}
			})
		}
	}
	out := firmware(t, m, 0x770, make([]byte, 32), 528)
	if out[0] != 0 || !allZero(out[16:]) {
		t.Fatalf("QUERY_VPORT_COUNTER: %x", out[:32])
	}
}

func TestFirmwareCountersTrackPacketsWithoutProfiling(t *testing.T) {
	m, mem, link := packetFixture(t)
	frames := [][]byte{ethernetFrame(), ethernetFrame(), ethernetFrame()}
	frames[1][0] = 1 // multicast
	for i := 0; i < 6; i++ {
		frames[2][i] = 255
	}
	frames[2][12], frames[2][13], frames[2][14] = 0x81, 0, 5<<5
	for i, frame := range frames {
		address := uint64(0x60000 + i*256)
		copy(mem.data[address:], frame)
		wqe := mem.data[0x50000+i*64 : 0x50000+(i+1)*64]
		binary.BigEndian.PutUint32(wqe, uint32(i)<<8|0xa)
		binary.BigEndian.PutUint32(wqe[4:], 1<<8|3)
		wqe[11] = 8
		binary.BigEndian.PutUint32(wqe[32:], uint32(len(frame)))
		binary.BigEndian.PutUint32(wqe[36:], 0x144)
		binary.BigEndian.PutUint64(wqe[40:], address)
		receiveWQE := mem.data[0x51000+i*16 : 0x51000+(i+1)*16]
		binary.BigEndian.PutUint32(receiveWQE, 128)
		binary.BigEndian.PutUint32(receiveWQE[4:], 0x144)
		binary.BigEndian.PutUint64(receiveWQE[8:], uint64(0x62000+i*256))
	}
	binary.BigEndian.PutUint32(mem.data[0x30014:], 3)
	binary.BigEndian.PutUint32(mem.data[0x30018:], 3)
	ringSend(t, m, 1)
	link.blocked = true
	if err := m.HandleEvents(); err != nil {
		t.Fatal(err)
	}
	if out := firmware(t, m, 0x770, make([]byte, 32), 528); !allZero(out[16:]) {
		t.Fatal("backpressure counted as transmission")
	}
	link.blocked = false
	if err := m.HandleEvents(); err != nil {
		t.Fatal(err)
	}
	if len(link.tx) != 3 {
		t.Fatalf("transmitted %d packets", len(link.tx))
	}
	for _, frame := range frames {
		if _, err := m.receive(m.objects[resourceKey{0x908, 1}], frame, 0); err != nil {
			t.Fatal(err)
		}
	}
	// No receive buffer remains. This packet must not count as received.
	if _, err := m.receive(m.objects[resourceKey{0x908, 1}], frames[0], 0); err != nil {
		t.Fatal(err)
	}
	out := firmware(t, m, 0x770, make([]byte, 32), 528)
	if out[0] != 0 {
		t.Fatalf("status %x", out[0])
	}
	for _, offset := range []int{112, 128, 144, 160, 176, 192} {
		if binary.BigEndian.Uint64(out[offset:]) != 1 || binary.BigEndian.Uint64(out[offset+8:]) != 60 {
			t.Fatalf("class at %d: %x", offset, out[offset:offset+16])
		}
	}
	for _, spec := range []struct {
		group, priority byte
		values          map[int]uint64
	}{
		{0, 0, map[int]uint64{0: 3, 8: 3, 32: 180, 40: 180, 48: 1, 56: 1, 64: 1, 72: 1}},
		{1, 0, map[int]uint64{0: 180, 8: 1, 40: 180, 48: 1, 72: 1, 80: 1, 88: 1, 96: 1}},
		{2, 0, map[int]uint64{8: 192, 16: 3, 24: 1, 32: 1, 88: 3}},
		{0x10, 0, map[int]uint64{0: 120, 32: 2, 40: 120, 72: 2}},
		{0x10, 5, map[int]uint64{0: 60, 32: 1, 40: 60, 72: 1}},
		{0x10, 7, map[int]uint64{0: 0, 32: 0, 40: 0, 72: 0}},
	} {
		out = firmware(t, m, 0x805, counterRegister(spec.group, spec.priority), 272)
		if out[0] != 0 {
			t.Fatalf("group %x status %x", spec.group, out[0])
		}
		for offset, want := range spec.values {
			if got := binary.BigEndian.Uint64(out[24+offset:]); got != want {
				t.Fatalf("group %x priority %d offset %d = %d, want %d", spec.group, spec.priority, offset, got, want)
			}
		}
	}
	in := make([]byte, 32)
	in[24] = 0x80
	out = firmware(t, m, 0x770, in, 528)
	if binary.BigEndian.Uint64(out[144:]) != 1 {
		t.Fatal("clear did not return previous value")
	}
	if out = firmware(t, m, 0x770, make([]byte, 32), 528); !allZero(out[16:]) {
		t.Fatal("clear did not reset vport counters")
	}
	out = firmware(t, m, 0x805, counterRegister(0, 0), 272)
	if binary.BigEndian.Uint64(out[24:]) != 3 {
		t.Fatal("vport clear changed port counters")
	}
	m.Reset()
	m.enabled, m.initialized = true, true
	out = firmware(t, m, 0x805, counterRegister(0, 0), 272)
	if !allZero(out[24:]) {
		t.Fatal("device reset retained counters")
	}
	out = firmware(t, m, 0x770, make([]byte, 32), 528)
	if !allZero(out[16:]) {
		t.Fatal("device reset retained clear baseline")
	}
}

func TestFirmwareCounterRequestValidation(t *testing.T) {
	for _, tc := range []struct {
		name    string
		op      uint16
		input   []byte
		outSize int
		status  byte
	}{
		{"vport short input", 0x770, make([]byte, 16), 528, 0x50},
		{"vport short output", 0x770, make([]byte, 32), 16, 0x51},
		{"register short input", 0x805, counterRegister(0, 0)[:32], 272, 0x50},
		{"register short output", 0x805, counterRegister(0, 0), 32, 0x51},
		{"unknown group", 0x805, counterRegister(0x3f, 0), 272, 2},
		{"invalid priority", 0x805, counterRegister(0x10, 8), 272, 3},
		{"unexpected priority", 0x805, counterRegister(0, 1), 272, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, _ := newTestModel(t)
			m.enabled, m.initialized = true, true
			if out := firmware(t, m, tc.op, tc.input, tc.outSize); out[0] != tc.status {
				t.Fatalf("status %x want %x", out[0], tc.status)
			}
		})
	}
	for _, offset := range []int{16, 17, 18, 20, 21, 22, 24} {
		m, _ := newTestModel(t)
		m.enabled, m.initialized = true, true
		in := counterRegister(0, 0)
		in[offset] = 0x80
		if out := firmware(t, m, 0x805, in, 272); out[0] != 3 {
			t.Fatalf("PPCNT invalid byte %d accepted", offset)
		}
	}
	for _, offset := range []int{2, 4, 8, 9, 10, 12, 23, 24, 25, 31} {
		m, _ := newTestModel(t)
		m.enabled, m.initialized = true, true
		in := make([]byte, 32)
		in[offset] = 2
		if out := firmware(t, m, 0x770, in, 528); out[0] != 3 {
			t.Fatalf("vport invalid byte %d accepted", offset)
		}
	}
	m, _ := newTestModel(t)
	m.enabled, m.initialized = true, true
	in := counterRegister(0, 0)
	in[7] = 0
	if out := firmware(t, m, 0x805, in, 272); out[0] != 3 {
		t.Fatal("PPCNT write accepted")
	}
}

func TestFirmwareCounterSFIsolation(t *testing.T) {
	m, _ := sfManager(t)
	mustCommand(t, m, opAllocSF, sfRequest(SFBaseID, 16))
	child := m.sfs[0].model
	child.counters.rx.record(ethernetFrame())
	child.counters.rx.class[0].packets += 1 << 32 // exercise 64-bit serialization
	in := make([]byte, 32)
	in[8] = 0x80
	binary.BigEndian.PutUint16(in[10:], SFBaseID)
	out := firmware(t, m, 0x770, in, 528)
	if out[0] != 0 || binary.BigEndian.Uint64(out[144:]) != 1+(1<<32) {
		t.Fatalf("SF counters: %x", out[144:160])
	}
	if out := firmware(t, m, 0x770, make([]byte, 32), 528); !allZero(out[16:]) {
		t.Fatal("SF counters leaked to PF")
	}
	in[24] = 0x80
	if out := firmware(t, m, 0x770, in, 16); out[0] != 0x51 {
		t.Fatal("short clear accepted")
	}
	out = firmware(t, child, 0x770, make([]byte, 32), 528)
	if binary.BigEndian.Uint64(out[144:]) != 1+(1<<32) {
		t.Fatal("invalid clear changed SF counters")
	}
	in[9] = 2
	if out := firmware(t, m, 0x770, in, 528); out[0] != 3 {
		t.Fatal("remote query ignored invalid port selector")
	}
}
