// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"encoding/binary"
	"errors"
	"testing"
)

func TestHighMSIXVectorNotificationAndReset(t *testing.T) {
	m, _ := newTestModel(t)
	for _, vector := range []uint{63, 64, 127, 128, 227} {
		m.notifyEQ(&eventQueue{vector: vector, producer: 1, armed: true})
	}
	for word, want := range []uint64{1 << 63, 1 | 1<<63, 1, 1 << 35} {
		if got := m.MSIXPendingWord(uint32(word)); got != want {
			t.Fatalf("word %d=%x want=%x", word, got, want)
		}
		if got := m.MSIXPendingWord(uint32(word)); got != 0 {
			t.Fatalf("word %d repeated=%x", word, got)
		}
	}
	m.notifyEQ(&eventQueue{vector: 227, producer: 1, armed: true})
	m.Reset()
	if got := m.MSIXPendingWord(3); got != 0 {
		t.Fatalf("reset retained high IRQ=%x", got)
	}
}

func firmware(t *testing.T, m *Model, op uint16, in []byte, outSize int) []byte {
	t.Helper()
	binary.BigEndian.PutUint16(in, op)
	out := make([]byte, outSize)
	if err := m.dispatch(in, out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestHCACapabilitiesAndLifecycle(t *testing.T) {
	m, _ := newTestModel(t)
	for _, step := range []struct {
		op     uint16
		inLen  int
		status byte
	}{{0x102, 32, 4}, {0x104, 16, 0}, {0x102, 32, 4}, {0x105, 16, 0}, {0x104, 16, 0}} {
		if out := firmware(t, m, step.op, make([]byte, step.inLen), 16); out[0] != step.status {
			t.Fatalf("opcode %x status %x", step.op, out[0])
		}
	}
	m.issi = 1
	caps := firmware(t, m, 0x100, make([]byte, 16), 4112)
	if caps[0] != 0 || get(caps[16:], "cmd_hca_cap", "log_max_eq") != 8 || caps[16+55] != 1 {
		t.Fatalf("capabilities: %x", caps[:80])
	}
	proposed := append(make([]byte, 16), caps[16:]...)
	// Page geometry can change; unimplemented offload bits cannot.
	set(proposed[16:], "cmd_hca_cap", "log_uar_page_sz", 4)
	if out := firmware(t, m, 0x109, proposed, 16); out[0] != 0 {
		t.Fatalf("set page geometry %x", out)
	}
	set(proposed[16:], "cmd_hca_cap", "roce", 1)
	if out := firmware(t, m, 0x109, proposed, 16); out[0] != 3 || get(m.caps[:], "cmd_hca_cap", "roce") != 0 {
		t.Fatal("accepted unavailable RDMA")
	}
	if out := firmware(t, m, 0x102, make([]byte, 32), 16); out[0] != 0 {
		t.Fatal("init failed")
	}
	if out := firmware(t, m, 0x109, proposed, 16); out[0] != 4 {
		t.Fatal("changed initialized HCA")
	}
	if out := firmware(t, m, 0x105, make([]byte, 16), 12); out[0] != 4 {
		t.Fatal("disabled initialized HCA")
	}
	if out := firmware(t, m, 0x103, make([]byte, 16), 16); out[0] != 0 || m.initialized {
		t.Fatal("teardown failed")
	}
}

func TestHostEndiannessRegister(t *testing.T) {
	m, _ := newTestModel(t)
	m.enabled = true
	in := make([]byte, 32)
	binary.BigEndian.PutUint16(in[10:], 0x7004)
	in[16] = 0x80
	if out := firmware(t, m, 0x805, in, 32); out[0] != 0 || out[16] != 0x80 {
		t.Fatalf("set endian: %x", out)
	}
	in[7] = 1
	in[16] = 0
	if out := firmware(t, m, 0x805, in, 32); out[0] != 0 || out[16] != 0x80 {
		t.Fatalf("read endian: %x", out)
	}
	in[7] = 0
	in[16] = 1
	if out := firmware(t, m, 0x805, in, 32); out[0] != 3 || m.hostEndian != 0x80 {
		t.Fatal("invalid register changed state")
	}
}

func createTestEQ(t *testing.T, m *Model) byte {
	t.Helper()
	m.enabled = true
	m.initialized = true
	uar := firmware(t, m, 0x802, make([]byte, 16), 16)
	if uar[0] != 0 || uar[11] != 2 {
		t.Fatalf("allocate UAR: %x", uar)
	}
	// Independent byte-level Linux EQ context: four entries, vector 3, UAR 2.
	in := make([]byte, 280)
	in[28] = 2
	in[31] = 2
	in[39] = 3
	binary.BigEndian.PutUint64(in[88:], 1<<10)
	binary.BigEndian.PutUint64(in[272:], 0x20000)
	out := firmware(t, m, 0x301, in, 16)
	if out[0] != 0 || out[11] != 1 {
		t.Fatalf("create EQ: %x", out)
	}
	return out[11]
}

func TestEventQueueOwnershipArmingAndWrap(t *testing.T) {
	m, mem := newTestModel(t)
	id := createTestEQ(t, m)
	var data [32]byte
	binary.BigEndian.PutUint32(data[:], 0x80000002)
	for i := uint32(0); i < 9; i++ {
		writeBE(t, m, 0x2040, uint32(id)<<24|i)
		if err := m.postEvent(10, data); err != nil {
			t.Fatal(err)
		}
		entry := mem.data[0x20000+(i%4)*64:][:64]
		if entry[1] != 10 || entry[63] != byte((i/4)%2) || !bytes.Equal(entry[32:36], data[:4]) {
			t.Fatalf("event %d: %x", i, entry)
		}
		if m.MSIXPending() != 8 || m.MSIXPending() != 0 {
			t.Fatal("interrupt missing or repeated")
		}
		if got := mem.writes[len(mem.writes)-2:]; got[1] != got[0]+63 {
			t.Fatal("ownership not last")
		}
	}
	// Posting while unarmed preserves the event; arm sees the outstanding event.
	if err := m.postEvent(10, data); err != nil {
		t.Fatal(err)
	}
	if m.MSIXPending() != 0 {
		t.Fatal("unarmed interrupt")
	}
	writeBE(t, m, 0x2040, uint32(id)<<24|9)
	if m.MSIXPending() != 8 {
		t.Fatal("lost event during arm")
	}
	// A different UAR must not consume or arm this EQ.
	writeBE(t, m, 0x3040, uint32(id)<<24|10)
	if m.eqs[id].consumer != 9 {
		t.Fatal("foreign UAR consumed EQ")
	}
	m.Reset()
	if len(m.eqs) != 0 || len(m.resources) != 0 || m.MSIXPending() != 0 {
		t.Fatal("reset leaked resources")
	}
}

func TestEventQueueFullAndDMAFailure(t *testing.T) {
	m, mem := newTestModel(t)
	id := createTestEQ(t, m)
	for range 4 {
		if err := m.postEvent(10, [32]byte{}); err != nil {
			t.Fatal(err)
		}
	}
	before := bytes.Clone(mem.data[0x20000:0x20100])
	if err := m.postEvent(10, [32]byte{}); err == nil || err.Error() != "mlx5 event queue is full" {
		t.Fatalf("full: %v", err)
	}
	if !bytes.Equal(before, mem.data[0x20000:0x20100]) {
		t.Fatal("overwrote unconsumed event")
	}
	writeBE(t, m, 0x2040, uint32(id)<<24|4)
	m.MSIXPending()
	mem.failWrite = 0x2003f
	if err := m.postEvent(10, [32]byte{}); !errors.Is(err, errMemory) {
		t.Fatalf("DMA: %v", err)
	}
	if m.eqs[id].producer != 4 || m.MSIXPending() != 0 {
		t.Fatal("failed DMA completed")
	}
}

func TestCommandEventFollowsDescriptorOwnership(t *testing.T) {
	m, mem := newTestModel(t)
	id := createTestEQ(t, m)
	writeBE(t, m, 0x2040, uint32(id)<<24)
	d := request(mem, 31, 0x10a, 112)
	writeBE(t, m, 0x18, 1<<31)
	if d[63] != 0 || binary.BigEndian.Uint32(mem.data[0x20020:]) != 1<<31 || m.MSIXPending() != 8 {
		t.Fatal("command event missing")
	}
	writes := mem.writes
	if writes[len(writes)-3] != 0x17ff || writes[len(writes)-2] != 0x20000 {
		t.Fatalf("event preceded command ownership: %x", writes)
	}
}

func TestUARAllocationReservesWholeInitializationSegment(t *testing.T) {
	m, _ := newTestModel(t)
	m.initialized = true
	id := mustCommand(t, m, 0x802, make([]byte, 16))
	if id != 2 {
		t.Fatalf("4 KiB UAR %d overlaps 8 KiB initialization segment", id)
	}
	m.Reset()
	m.initialized = true
	set(m.caps[:], "cmd_hca_cap", "log_uar_page_sz", 4)
	id = mustCommand(t, m, 0x802, make([]byte, 16))
	if id != 1 {
		t.Fatalf("64 KiB UAR %d", id)
	}
}

func TestAdapterPSIDUsesPublishedWireOffset(t *testing.T) {
	m, _ := newTestModel(t)
	m.initialized = true
	out := firmware(t, m, 0x101, make([]byte, 16), 272)
	if out[0] != 0 || string(bytes.TrimRight(out[256:272], "\x00")) != "VMCTL_SOFTWARE" || !allZero(out[16:256]) {
		t.Fatalf("QUERY_ADAPTER identity: %x", out)
	}
}

func TestFlowContextIncludesAllExecuteASOSlots(t *testing.T) {
	// The public interface reserves four 64-bit execute-ASO slots before
	// the tail; destinations begin at bit 0x1800, not 0x1780.
	if wireLayouts["flow_context"].size != 768 || field("flow_context", "destination").offset != 0x1800 || wireLayouts["set_fte_in"].size != 832 {
		t.Fatal("flow context does not match the mlx5 command interface")
	}
}

func TestPortAdminChangesNotifyDriverAndKeepVportPolicy(t *testing.T) {
	m, mem := newTestModel(t)
	eqn := createTestEQ(t, m)
	m.eqs[eqn].mask[0] = 1 << 9
	m.SetPacketLink(&testLink{})
	for index, admin := range []byte{2, 1} {
		in := make([]byte, 32)
		binary.BigEndian.PutUint16(in[10:], 0x5006)
		in[17], in[18], in[20] = 1, admin, 0x80
		if out := firmware(t, m, 0x805, in, 32); out[0] != 0 {
			t.Fatalf("PAOS write: %x", out)
		}
		event := mem.data[0x20000+index*64 : 0x20040+index*64]
		wantSubtype := byte(1)
		if admin == 1 {
			wantSubtype = 4
		}
		if event[1] != 9 || event[3] != wantSubtype || event[40] != 0x10 || m.eqs[eqn].producer != uint32(index+1) {
			t.Fatalf("port notification: %x", event)
		}
		out := firmware(t, m, 0x750, make([]byte, 16), 16)
		wantState := byte(0x20) // AUTO policy survives physical down/up.
		if admin == 1 {
			wantState |= 1
		}
		if out[0] != 0 || out[15] != wantState {
			t.Fatalf("vport state: %x", out)
		}
	}
}

// Linux creates its command EQ in polling mode, then enables the IRQ and
// switches subsequent commands to events. CREATE_EQ must not complete in the
// new queue: that polled command may already have been freed when it is armed.
func TestCreatingCommandEQDoesNotEnqueueItsOwnCompletion(t *testing.T) {
	m, mem := newTestModel(t)
	m.enabled, m.initialized = true, true
	firmware(t, m, 0x802, make([]byte, 16), 16)
	for id := byte(1); id <= 2; id++ {
		input := make([]byte, 280)
		binary.BigEndian.PutUint16(input, 0x301)
		input[28], input[31], input[39] = 2, 2, 3
		binary.BigEndian.PutUint64(input[88:], 1<<10)
		page := uint64(0x20000) + uint64(id-1)*0x1000
		binary.BigEndian.PutUint64(input[272:], page)
		for index := range 4 {
			mem.data[page+uint64(index)*64+63] = 1
		}
		descriptor := request(mem, 0, 0x301, 16)
		binary.BigEndian.PutUint32(descriptor[4:], uint32(len(input)))
		binary.BigEndian.PutUint64(descriptor[8:], 0x4000)
		copy(descriptor[16:32], input[:16])
		chain(mem, 0x4000, len(input)-16, descriptor[60])
		copy(mem.data[0x4000:], input[16:])
		signDescriptor(descriptor)
		writeBE(t, m, commandDoorbell, 1)
		if descriptor[63] != 0 || descriptor[32] != 0 || descriptor[43] != id {
			t.Fatalf("create EQ %d: %x", id, descriptor)
		}
		if m.eqs[id].producer != 0 || mem.data[page+63] != 1 {
			t.Fatalf("CREATE_EQ completed into new EQ %d", id)
		}
		writeBE(t, m, 0x2040, uint32(id)<<24)
		if id == 1 {
			if m.MSIXPending() != 0 {
				t.Fatal("arming new command EQ replayed polled completion")
			}
		} else {
			// Creating another queue still completes in the already-existing one.
			if m.eqs[1].producer != 1 || binary.BigEndian.Uint32(mem.data[0x20020:]) != 1 || m.MSIXPending() != 8 {
				t.Fatal("existing command EQ lost CREATE_EQ completion")
			}
		}
	}
}
