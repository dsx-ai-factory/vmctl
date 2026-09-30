// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math/bits"
	"testing"
)

var errMemory = errors.New("unmapped guest memory")

type memory struct {
	data                []byte
	writes              []uint64
	failRead, failWrite uint64
}

func (m *memory) Read(address uint64, out []byte) error {
	if address == m.failRead || address > uint64(len(m.data)) || uint64(len(out)) > uint64(len(m.data))-address {
		return errMemory
	}
	copy(out, m.data[address:])
	return nil
}

func (m *memory) Write(address uint64, data []byte) error {
	if address == m.failWrite || address > uint64(len(m.data)) || uint64(len(data)) > uint64(len(m.data))-address {
		return errMemory
	}
	m.writes = append(m.writes, address)
	copy(m.data[address:], data)
	return nil
}

func newTestModel(t *testing.T) (*Model, *memory) {
	t.Helper()
	mem := &memory{data: make([]byte, 1<<20), failRead: ^uint64(0), failWrite: ^uint64(0)}
	m, err := New(mem)
	if err != nil {
		t.Fatal(err)
	}
	writeBE(t, m, 0x10, 0)
	writeBE(t, m, 0x14, 0x1000)
	return m, mem
}

func writeBE(t *testing.T, m *Model, offset uint64, value uint32) {
	t.Helper()
	if err := m.Write(offset, uint64(bits.ReverseBytes32(value)), 4); err != nil {
		t.Fatal(err)
	}
}

// Construct byte-level driver requests independently of model constants. Linux
// v6.12 mlx5_cmd_layout is 64 bytes; mailboxes have 512 data bytes and a 64-byte
// control tail, aligned to 1024. Tests never inspect external source files.
func request(mem *memory, slot int, opcode uint16, outputSize uint32) []byte {
	d := mem.data[0x1000+slot*64 : 0x1000+(slot+1)*64]
	clear(d)
	d[0], d[60], d[63] = 7, 0x42, 1
	binary.BigEndian.PutUint32(d[4:8], 16)
	binary.BigEndian.PutUint16(d[16:18], opcode)
	binary.BigEndian.PutUint32(d[56:60], outputSize)
	if outputSize > 16 {
		binary.BigEndian.PutUint64(d[48:56], 0x8000)
		chain(mem, 0x8000, int(outputSize)-16, d[60])
	}
	signDescriptor(d)
	return d
}

func signDescriptor(d []byte) { d[61] = 0; d[61] = ^xor(d) }

func chain(mem *memory, address uint64, size int, token byte) {
	for i := 0; size > 0; i++ {
		b := mem.data[address : address+576]
		clear(b)
		if size > 512 {
			binary.BigEndian.PutUint64(b[560:568], address+1024)
		}
		binary.BigEndian.PutUint32(b[568:572], uint32(i))
		b[573] = token
		size -= 512
		address += 1024
	}
}

func TestInitializationAndPollingCommands(t *testing.T) {
	m, mem := newTestModel(t)
	if m.Read(4, 4) != 0x00000500 || m.Read(0x14, 4) != 0x56100000 {
		t.Fatal("wrong register byte order/revision/geometry")
	}
	d := request(mem, 0, 0x104, 16)
	writeBE(t, m, 0x18, 1)
	if d[63] != 0 || d[32] != 0 || !m.enabled || xor(d) != 0xff {
		t.Fatalf("ENABLE_HCA: %x", d)
	}
	if !bytes.Equal(d[16:18], []byte{1, 4}) || d[60] != 0x42 {
		t.Fatal("completion clobbered input or token")
	}
	writes := len(mem.writes)
	writeBE(t, m, 0x18, 1)
	if len(mem.writes) != writes {
		t.Fatal("duplicate doorbell reran software-owned command")
	}
	d = request(mem, 31, 0x10a, 112)
	writeBE(t, m, 0x18, 1<<31)
	if d[32] != 0 || d[63] != 0 || binary.BigEndian.Uint32(mem.data[0x8000+92:]) != 2 {
		t.Fatal("QUERY_ISSI mailbox response")
	}
	if xor(mem.data[0x8000:0x8240]) != 0xff || xor(mem.data[0x8200:0x823f]) != 0xff {
		t.Fatal("mailbox signatures")
	}
	if got := mem.writes[len(mem.writes)-3:]; got[0] != 0x8000 || got[1] != 0x17e0 || got[2] != 0x17ff {
		t.Fatalf("ownership released before output: %x", got)
	}
	d = request(mem, 2, 0x10b, 16)
	binary.BigEndian.PutUint16(d[26:28], 1)
	signDescriptor(d)
	writeBE(t, m, 0x18, 1<<2)
	if d[32] != 0 || m.issi != 1 {
		t.Fatal("SET_ISSI")
	}
	d = request(mem, 1, 0x107, 16)
	binary.BigEndian.PutUint16(d[22:24], 1)
	signDescriptor(d)
	writeBE(t, m, 0x18, 2)
	if d[32] != 0 || binary.BigEndian.Uint32(d[44:48]) != 0 {
		t.Fatal("QUERY_PAGES")
	}
	m.Reset()
	if m.enabled || m.issi != 0 || m.Read(0x14, 4) != 0x56000000 {
		t.Fatal("reset retained function state")
	}
}

func TestUnsupportedCommandsAndFunctionsAreNotSuccessful(t *testing.T) {
	for _, op := range []uint16{0xffff} {
		m, mem := newTestModel(t)
		d := request(mem, 0, op, 16)
		writeBE(t, m, 0x18, 1)
		if d[32] != 2 || d[63] != 0 {
			t.Fatalf("unimplemented opcode %x succeeded: %x", op, d)
		}
	}
	m, mem := newTestModel(t)
	d := request(mem, 0, 0x104, 16)
	binary.BigEndian.PutUint16(d[26:28], 1)
	signDescriptor(d)
	writeBE(t, m, 0x18, 1)
	if d[32] != 3 || m.enabled {
		t.Fatal("enabled an unimplemented VF")
	}
	d = request(mem, 0, 0xffff, 16)
	binary.BigEndian.PutUint32(d[4:8], 528)
	binary.BigEndian.PutUint64(d[8:16], 0x4000)
	chain(mem, 0x4000, 512, d[60])
	signDescriptor(d)
	writeBE(t, m, 0x18, 1)
	if d[63] != 0 || d[32] != 2 {
		t.Fatal("unsupported mailbox command did not return BAD_OP")
	}
}

func TestPFDisableAndReenable(t *testing.T) {
	m, mem := newTestModel(t)
	for _, opcode := range []uint16{0x104, 0x105, 0x104} {
		d := request(mem, 0, opcode, 16)
		writeBE(t, m, 0x18, 1)
		if d[63] != 0 || d[32] != 0 {
			t.Fatalf("PF lifecycle opcode %x failed: %x", opcode, d)
		}
	}
	if !m.enabled {
		t.Fatal("PF was not reenabled")
	}
}

func TestLinuxHCACommandsWithTwelveByteOutput(t *testing.T) {
	m, mem := newTestModel(t)
	// Linux's enable_hca_out and disable_hca_out are 0x60 bits. These
	// commands use only inline output and must not traverse a mailbox.
	mem.failRead = 0x8000
	for _, opcode := range []uint16{0x104, 0x105} {
		d := request(mem, 0, opcode, 12)
		binary.BigEndian.PutUint64(d[48:56], 0x8000)
		signDescriptor(d)
		writeBE(t, m, 0x18, 1)
		if d[63] != 0 || d[32] != 0 || m.enabled != (opcode == 0x104) || xor(d) != 0xff {
			t.Fatalf("12-byte HCA completion for opcode %x: %x enabled=%t", opcode, d, m.enabled)
		}
	}
}

func TestShortFirmwareOutputDoesNotChangeState(t *testing.T) {
	for _, opcode := range []uint16{0x104, 0x105, 0x107, 0x10a, 0x10b} {
		m, mem := newTestModel(t)
		d := request(mem, 0, opcode, 8)
		writeBE(t, m, 0x18, 1)
		if d[63] != 0 || d[32] != 0x51 || m.enabled || m.issi != 0 {
			t.Fatalf("short output for opcode %x changed state or status: %x", opcode, d)
		}
	}
}

func TestMalformedCommandDelivery(t *testing.T) {
	for _, tt := range []struct {
		name   string
		change func([]byte, *memory)
		status byte
	}{
		{"transport", func(d []byte, _ *memory) { d[0] = 0 }, 0x10},
		{"short input", func(d []byte, _ *memory) { binary.BigEndian.PutUint32(d[4:8], 15) }, 7},
		{"large input", func(d []byte, _ *memory) { binary.BigEndian.PutUint32(d[4:8], ^uint32(0)) }, 7},
		{"short output", func(d []byte, _ *memory) { binary.BigEndian.PutUint32(d[56:60], 7) }, 8},
		{"unaligned output", func(d []byte, _ *memory) { binary.BigEndian.PutUint64(d[48:56], 0x8001) }, 4},
		{"wrong token", func(_ []byte, mem *memory) { mem.data[0x823d]++ }, 2},
		{"wrong block", func(_ []byte, mem *memory) { mem.data[0x823b]++ }, 3},
		{"descriptor alias", func(d []byte, _ *memory) { binary.BigEndian.PutUint64(d[48:56], 0x1000) }, 0x10},
		{"cycle", func(d []byte, mem *memory) {
			binary.BigEndian.PutUint32(d[56:60], 1040)
			binary.BigEndian.PutUint64(mem.data[0x8230:0x8238], 0x8000)
		}, 0x10},
	} {
		t.Run(tt.name, func(t *testing.T) {
			m, mem := newTestModel(t)
			d := request(mem, 0, 0x104, 112)
			tt.change(d, mem)
			signDescriptor(d)
			writeBE(t, m, 0x18, 1)
			if d[63] != tt.status<<1 || m.enabled || xor(d) != 0xff {
				t.Fatalf("malformed command side effects: %x enabled=%t", d, m.enabled)
			}
		})
	}
	m, mem := newTestModel(t)
	d := request(mem, 0, 0x104, 16)
	d[61] ^= 1
	writeBE(t, m, 0x18, 1)
	if d[63] != 2 || m.enabled {
		t.Fatal("bad descriptor checksum accepted")
	}
}

func TestDMAFailuresPreserveCauseAndDoNotReportSuccess(t *testing.T) {
	for _, tt := range []struct {
		name        string
		read, write uint64
		owned       bool
		operation   string
	}{
		{"descriptor read", 0x1000, ^uint64(0), true, "read command descriptor"},
		{"mailbox read", 0x8000, ^uint64(0), false, "read command mailbox"},
		{"mailbox write", ^uint64(0), 0x8000, false, "write output mailbox"},
		{"completion write", ^uint64(0), 0x1020, true, "write command completion"},
		{"ownership write", ^uint64(0), 0x103f, true, "release command ownership"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			m, mem := newTestModel(t)
			d := request(mem, 0, 0x10a, 112)
			mem.failRead, mem.failWrite = tt.read, tt.write
			err := m.Write(0x18, 0x01000000, 4)
			if !errors.Is(err, errMemory) || err.Error() != "mlx5 command DMA failed\n  operation: "+tt.operation+"\n  system error: unmapped guest memory" {
				t.Fatalf("lost DMA diagnostic: %v", err)
			}
			if (d[63]&1 != 0) != tt.owned || (!tt.owned && d[63] != 12) {
				t.Fatalf("DMA failure reported success: %x", d)
			}
		})
	}
}

func TestLongMailboxChainsAndInputTail(t *testing.T) {
	m, mem := newTestModel(t)
	d := request(mem, 0, 0x10a, 1040)
	writeBE(t, m, 0x18, 1)
	if d[63] != 0 || d[32] != 0 || xor(mem.data[0x8400:0x8640]) != 0xff {
		t.Fatal("multi-mailbox output")
	}
	d = request(mem, 0, 0x104, 16)
	binary.BigEndian.PutUint32(d[4:8], 528)
	binary.BigEndian.PutUint64(d[8:16], 0x4000)
	chain(mem, 0x4000, 512, d[60])
	binary.BigEndian.PutUint64(mem.data[0x4230:0x4238], ^uint64(0))
	signDescriptor(d)
	writeBE(t, m, 0x18, 1)
	if d[63] != 0 || d[32] != 0x50 {
		t.Fatalf("unused input tail was traversed or oversized command accepted: %x", d)
	}
}

func TestIndependentFunctionsAndInvalidAccesses(t *testing.T) {
	a, mem := newTestModel(t)
	b, _ := newTestModel(t)
	request(mem, 0, 0x104, 16)
	for _, size := range []uint32{0, 1, 2, 3, 8} {
		if err := a.Write(0x18, 0x01000000, size); err != nil {
			t.Fatal(err)
		}
		if a.Read(4, size) != 0 {
			t.Fatal("unsupported access width")
		}
	}
	if a.enabled {
		t.Fatal("invalid write executed command")
	}
	writeBE(t, a, 0x18, 1)
	if !a.enabled || b.enabled {
		t.Fatal("function state leaked")
	}
	if _, err := New(nil); err == nil || err.Error() != "mlx5 model requires guest DMA" {
		t.Fatalf("missing DMA: %v", err)
	}
}
