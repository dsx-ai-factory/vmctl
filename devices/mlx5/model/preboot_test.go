// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"encoding/binary"
	"errors"
	"testing"
)

func prebootFixture(t *testing.T) (*Model, *memory, *testLink) {
	t.Helper()
	m, mem := newTestModel(t)
	l := &testLink{}
	m.SetPacketLink(l)
	m.WritePreboot(0x14, 1<<9)
	// Literal register addresses and byte layouts mirror driver transactions.
	m.WritePreboot(0x2180, 0)
	m.WritePreboot(0x2184, 0x40000|12)
	m.WritePreboot(0x21c0, 0)
	m.WritePreboot(0x21c4, 0x42000|10)
	m.WritePreboot(0x2168, 0)
	m.WritePreboot(0x216c, 0x50000)
	m.WritePreboot(0x2104, 3<<30)
	return m, mem, l
}

func prebootSend(mem *memory, seq uint16, frame []byte) uint64 {
	wqe := mem.data[0x40000+int(seq%64)*64:][:64]
	clear(wqe)
	binary.BigEndian.PutUint32(wqe, uint32(seq)<<8|10)
	binary.BigEndian.PutUint32(wqe[4:], 1<<8|4)
	wqe[11] = 12
	binary.BigEndian.PutUint16(wqe[28:], 14)
	copy(wqe[30:44], frame[:14])
	binary.BigEndian.PutUint32(wqe[48:], uint32(len(frame)-14))
	binary.BigEndian.PutUint32(wqe[52:], 0x100)
	binary.BigEndian.PutUint64(wqe[56:], 0x60000)
	copy(mem.data[0x60000:], frame[14:])
	return binary.LittleEndian.Uint64(wqe)
}

func prebootReceive(mem *memory, seq uint16) {
	wqe := mem.data[0x42000+int(seq%64)*16:][:16]
	binary.BigEndian.PutUint32(wqe, 2048)
	binary.BigEndian.PutUint32(wqe[4:], 0x100)
	binary.BigEndian.PutUint64(wqe[8:], 0x62000)
}

func TestPrebootEthernetDriverDMAAndWrap(t *testing.T) {
	m, mem, l := prebootFixture(t)
	frame := append([]byte{2, 0, 0, 0, 0, 1, 2, 0, 0, 0, 0, 2, 8, 0}, bytes.Repeat([]byte{0x5a}, 180)...)
	if m.ReadPreboot(0x1fc)&(1<<26) == 0 || m.ReadPreboot(0x2100) != 0x13 {
		t.Fatal("Ethernet interface not ready")
	}
	for seq := uint16(0); seq < 1100; seq++ {
		prebootReceive(mem, seq)
		m.WritePreboot(0x21c8, uint32(seq+1)<<8)
		l.rx = append(l.rx, bytes.Clone(frame))
		if err := m.Write(0x3800+uint64(seq&1)*0x100, prebootSend(mem, seq, frame), 8); err != nil {
			t.Fatal(err)
		}
		if err := m.HandleEvents(); err != nil {
			t.Fatal(err)
		}
		if len(l.tx) != int(seq)+1 || !bytes.Equal(l.tx[seq], frame) || !bytes.Equal(mem.data[0x62000:][:len(frame)], frame) {
			t.Fatalf("packet mismatch at %d", seq)
		}
		for kind := uint32(0); kind < 2; kind++ {
			producer := uint32(seq)*2 + kind
			cqe := mem.data[0x50000+(producer%1024)*64:][:64]
			if cqe[63] != byte(kind*32)|byte((producer/1024)&1) || binary.BigEndian.Uint16(cqe[60:]) != seq || binary.BigEndian.Uint32(cqe[44:]) != uint32(len(frame)) {
				t.Fatalf("CQE %d: %x", producer, cqe)
			}
			if kind == 0 && binary.BigEndian.Uint32(cqe[56:]) != 1 || kind == 1 && binary.BigEndian.Uint32(cqe[32:]) != 2 {
				t.Fatalf("wrong QPN: %x", cqe)
			}
		}
	}
	if m.preboot.fault {
		t.Fatal("preboot faulted")
	}
}

func TestPrebootBackpressureDMAFaultAndDisable(t *testing.T) {
	m, mem, l := prebootFixture(t)
	frame := bytes.Repeat([]byte{1}, 60)
	l.blocked = true
	if err := m.Write(0x3800, prebootSend(mem, 0, frame), 8); err != nil {
		t.Fatal(err)
	}
	if err := m.HandleEvents(); err != nil {
		t.Fatal(err)
	}
	if m.preboot.tx.consumer != 0 || m.preboot.cqProducer != 0 {
		t.Fatal("completed a blocked send")
	}
	l.blocked = false
	mem.failRead = 0x60000
	if err := m.HandleEvents(); !errors.Is(err, errMemory) {
		t.Fatalf("lost DMA error: %v", err)
	}
	if !m.preboot.fault || len(l.tx) != 0 {
		t.Fatal("fault produced a packet")
	}
	m.Reset()
	mem.failRead = ^uint64(0)
	if err := m.HandleEvents(); err != nil {
		t.Fatal(err)
	}
	if m.preboot.active || len(l.tx) != 0 {
		t.Fatal("reset retained preboot ownership")
	}
	m.WritePreboot(0x14, 1<<9)
	m.WritePreboot(0x14, 1<<8)
	if m.enabled || m.initialized || m.preboot.active {
		t.Fatal("disable did not release HCA")
	}
}

func TestPrebootRejectsInvalidQueuesAndRevokedLink(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*Model, *memory)
	}{
		{"oversized ring", func(m *Model, _ *memory) { m.WritePreboot(0x2184, 0x40000|31); m.WritePreboot(0x2188, 1<<8) }},
		{"producer overrun", func(m *Model, _ *memory) { m.WritePreboot(0x2188, 65<<8) }},
		{"missing CQ", func(m *Model, _ *memory) { m.WritePreboot(0x216c, 0) }},
		{"wrong key", func(_ *Model, mem *memory) { mem.data[0x40000+55] = 1 }},
		{"oversized payload", func(_ *Model, mem *memory) { binary.BigEndian.PutUint32(mem.data[0x40000+48:], ^uint32(0)) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, mem, l := prebootFixture(t)
			if err := m.Write(0x3800, prebootSend(mem, 0, bytes.Repeat([]byte{1}, 60)), 8); err != nil {
				t.Fatal(err)
			}
			tc.mutate(m, mem)
			if err := m.HandleEvents(); err != nil {
				t.Fatal(err)
			}
			if !m.preboot.fault || len(l.tx) != 0 || m.preboot.cqProducer != 0 {
				t.Fatal("invalid request used DMA")
			}
		})
	}
	m, mem, l := prebootFixture(t)
	if err := m.Write(0x3800, prebootSend(mem, 0, bytes.Repeat([]byte{1}, 60)), 8); err != nil {
		t.Fatal(err)
	}
	m.hostFunctions = &hostFunctions{gate: false}
	if err := m.handlePreboot(); err != nil {
		t.Fatal(err)
	}
	if len(l.tx) != 0 {
		t.Fatal("preboot bypassed DPU port policy")
	}
}

func TestPrebootReceiveFilterAndPortReopen(t *testing.T) {
	m, mem, l := prebootFixture(t)
	frame := bytes.Repeat([]byte{4}, 60)
	prebootReceive(mem, 0)
	m.WritePreboot(0x21c8, 1<<8)
	l.rx = append(l.rx, frame)
	if err := m.HandleEvents(); err != nil {
		t.Fatal(err)
	}
	if m.preboot.rx.consumer != 0 || m.preboot.cqProducer != 0 {
		t.Fatal("foreign unicast reached RX")
	}
	m.WritePreboot(0x2104, 3<<30|1<<29)
	l.rx = append(l.rx, frame)
	if err := m.HandleEvents(); err != nil {
		t.Fatal(err)
	}
	if m.preboot.rx.consumer != 1 || !bytes.Equal(mem.data[0x62000:][:60], frame) {
		t.Fatal("promiscuous receive failed")
	}
	m.WritePreboot(0x2104, 0)
	if m.preboot.tx != (prebootRing{}) || m.preboot.rx != (prebootRing{}) || m.preboot.cqProducer != 0 || m.preboot.cqLow != 0 {
		t.Fatal("port close retained queue state")
	}
	l.rx = append(l.rx, frame)
	if err := m.HandleEvents(); err != nil {
		t.Fatal(err)
	}
	if len(l.rx) != 1 {
		t.Fatal("closed port consumed ingress")
	}
}
