// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestFreeMTTKeyCannotAuthorizeDMA(t *testing.T) {
	m, _, _ := packetFixture(t)
	in := make([]byte, 272)
	c := in[16:80]
	for name, value := range map[string]uint64{"free": 1, "access_mode_1_0": 1, "umr_en": 1, "pd": 1, "qpn": 0xffffff, "lr": 1, "lw": 1, "mkey_7_0": 0x45, "log_page_size": 12, "translations_octword_size": 2} {
		set(c, "mkc", name, value)
	}
	id := mustCommand(t, m, 0x200, in)
	if m.keyAllows(id<<8|0x45, 1, false) {
		t.Fatal("unregistered MTT key allowed DMA")
	}
	req := make([]byte, 16)
	binary.BigEndian.PutUint32(req[8:], id)
	mustCommand(t, m, 0x202, req)
	set(c, "mkc", "translations_octword_size", 1<<31)
	if out := firmware(t, m, 0x200, in, 16); out[0] != 3 {
		t.Fatal("unbounded MTT allocation")
	}
}

func TestUMRRegistersTranslatedPacketMemory(t *testing.T) {
	m, mem, _ := packetFixture(t)
	in := make([]byte, 272)
	c := in[16:80]
	for name, value := range map[string]uint64{"free": 1, "access_mode_1_0": 1, "umr_en": 1, "pd": 1, "qpn": 0xffffff, "mkey_7_0": 0x45, "log_page_size": 12, "translations_octword_size": 2} {
		set(c, "mkc", name, value)
	}
	// A four-entry key still receives the kernel's eight-entry (64-byte)
	// UMR DMA block. Padding must not expand its accessible translation table.
	id := mustCommand(t, m, 0x200, in)
	sq := m.objects[resourceKey{0x904, 1}]
	sq.registrationOnly = true
	sq.ring.logSize = 3
	w := mem.data[0x50000:0x50090]
	w[3] = 0x25
	binary.BigEndian.PutUint32(w[4:], 1<<8|9)
	w[11] = 8
	binary.BigEndian.PutUint32(w[12:], id<<8|0x45)
	w[16] = 0x20
	binary.BigEndian.PutUint16(w[20:], 4)
	binary.BigEndian.PutUint64(w[24:], 1<<29|1<<13|1<<7|1<<6|1<<1|1|1<<17|1<<18)
	for name, value := range map[string]uint64{"pd": 1, "mkey_7_0": 0x45, "start_addr": 0x100000000, "len": 8192, "log_page_size": 12, "lr": 1, "lw": 1} {
		set(w[64:128], "mkc", name, value)
	}
	binary.BigEndian.PutUint32(w[128:], 64)
	binary.BigEndian.PutUint32(w[132:], 0x144)
	binary.BigEndian.PutUint64(w[136:], 0x80000)
	binary.BigEndian.PutUint64(mem.data[0x80000:], 0x60003)
	binary.BigEndian.PutUint64(mem.data[0x80008:], 0x90003)
	binary.BigEndian.PutUint32(mem.data[0x30014:], 3)
	progress, err := m.transmit(1, sq)
	if err != nil {
		t.Fatal(err)
	}
	if !progress || !m.keyAllows(id<<8|0x45, 1, true) {
		t.Fatal("UMR did not register memory")
	}
	if mem.data[0x4003f] != 0 {
		t.Fatal("UMR failed completion")
	}
	if len(m.mkeyPages[id]) != 4 {
		t.Fatal("alignment padding expanded key capacity")
	}
	// Padding cannot smuggle additional translations past the key boundary.
	paddedRequest := bytes.Clone(w)
	paddedRequest[16] = 0x40
	binary.BigEndian.PutUint64(mem.data[0x80020:], 0xa0003)
	if ok, err := m.applyUMR(sq, paddedRequest); err != nil {
		t.Fatal(err)
	} else if ok {
		t.Fatal("accepted nonzero translation padding")
	}
	clear(mem.data[0x80020:0x80028])
	// A failed update must not publish a changed context or translation table.
	for _, change := range []func([]byte){
		func(b []byte) { b[16] = 0x20 }, // Key is already registered.
		func(b []byte) { b[24] = 0x80 }, // Unsupported update-mask bit.
		func(b []byte) { binary.BigEndian.PutUint16(b[20:], 0xffff) },
		func(b []byte) { set(b[64:128], "mkc", "pd", 0xffffff) },
		func(b []byte) { binary.BigEndian.PutUint32(b[132:], 0x145) },
	} {
		request := bytes.Clone(w)
		request[16] = 0x40
		change(request)
		old := bytes.Clone(m.mkeys[id])
		if ok, err := m.applyUMR(sq, request); err != nil {
			t.Fatal(err)
		} else if ok {
			t.Fatal("invalid UMR update accepted")
		}
		if !bytes.Equal(old, m.mkeys[id]) || m.mkeyPages[id][0] != 0x60003 {
			t.Fatal("failed UMR changed memory registration")
		}
	}
	key := id<<8 | 0x45
	data := []byte{1, 2, 3, 4}
	if ok, err := m.keyTransfer(key, 1, 0x100000ffe, data, true); err != nil {
		t.Fatal(err)
	} else if !ok {
		t.Fatal("valid cross-page transfer rejected")
	}
	if mem.data[0x60ffe] != 1 || mem.data[0x60fff] != 2 || mem.data[0x90000] != 3 || mem.data[0x90001] != 4 {
		t.Fatal("MTT mapping did not cross noncontiguous pages")
	}
	for _, tc := range []struct {
		key, pd uint32
		addr, n uint64
	}{{key, 2, 0x100000000, 4}, {key ^ 1, 1, 0x100000000, 4}, {key, 1, 0xffffffff, 4}, {key, 1, 0x100001fff, 2}, {key, 1, ^uint64(0) - 1, 4}} {
		if m.keyRange(tc.key, tc.pd, tc.addr, tc.n, true) {
			t.Fatal("invalid DMA range authorized")
		}
	}
	m.mkeyPages[id][1] &^= 2
	if m.keyRange(key, 1, 0x100000ffe, 4, true) {
		t.Fatal("ignored page write permission")
	}
	m.mkeyPages[id][1] |= 2
	// Feed a translated packet through the ordinary Ethernet SQ consumer.
	sq.registrationOnly = false
	frame := ethernetFrame()
	copy(mem.data[0x60000:], frame)
	tx := mem.data[0x500c0:0x50100]
	tx[3] = 0xa
	binary.BigEndian.PutUint16(tx[1:], 3)
	binary.BigEndian.PutUint32(tx[4:], 1<<8|3)
	tx[11] = 8
	binary.BigEndian.PutUint32(tx[32:], uint32(len(frame)))
	binary.BigEndian.PutUint32(tx[36:], key)
	binary.BigEndian.PutUint64(tx[40:], 0x100000000)
	binary.BigEndian.PutUint32(mem.data[0x30014:], 4)
	if ok, err := m.transmit(1, sq); err != nil {
		t.Fatal(err)
	} else if !ok {
		t.Fatal("translated Ethernet send failed")
	}
	if link := m.link.(*testLink); len(link.tx) != 1 || !bytes.Equal(link.tx[0], frame) {
		t.Fatal("translated packet contents changed")
	}

}
