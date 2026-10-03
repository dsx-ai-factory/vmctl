// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func ownedReceiveFixture(t *testing.T) (*Model, *memory, *testLink, uint16, uint32, uint32, uint32, uint32, uint32) {
	t.Helper()
	m, mem, uid, _, cq, sq, _ := devxQueueFixture(t)
	pd := get32(m.objects[resourceKey{0x904, sq}].context[48:], "wq", "pd")
	umem := steeringRequest(uid, 64)
	binary.BigEndian.PutUint64(umem[40:], 2)
	binary.BigEndian.PutUint64(umem[48:], 0x60003)
	binary.BigEndian.PutUint64(umem[56:], 0x64003)
	mid := mustCommand(t, m, 0xa08, umem)
	key := registeredKeyInput(uid, pd, mid)
	kid := mustCommand(t, m, 0x200, key)
	rq := steeringRequest(uid, 280)
	set(rq[32:], "rqc", "cqn", uint64(cq))
	set(rq[32:], "rqc", "vsd", 1)
	for name, v := range map[string]uint64{"pd": uint64(pd), "wq_type": 1, "log_wq_stride": 4, "log_wq_sz": 2, "dbr_addr": 0x32000} {
		set(rq[80:], "wq", name, v)
	}
	binary.BigEndian.PutUint64(rq[272:], 0x52000)
	rqn := mustCommand(t, m, 0x908, rq)
	ready := steeringRequest(uid, 272)
	binary.BigEndian.PutUint32(ready[8:], rqn)
	set(ready[32:], "rqc", "state", 1)
	mustCommand(t, m, 0x909, ready)
	td := mustCommand(t, m, 0x816, steeringRequest(uid, 16))
	tir := steeringRequest(uid, 272)
	set(tir[32:], "tirc", "transport_domain", uint64(td))
	set(tir[32:], "tirc", "inline_rqn", uint64(rqn))
	tid := mustCommand(t, m, 0x900, tir)
	table, group := ownedTable(t, m, 0, 0, 0)
	rule := entryJump(0, table, group, tid)
	rule[16] = 0
	binary.BigEndian.PutUint32(rule[832:], 2<<24|tid)
	mustCommand(t, m, 0x936, rule)
	root := make([]byte, 64)
	binary.BigEndian.PutUint32(root[20:], table)
	mustCommand(t, m, 0x92f, root)
	postOwnedReceive(mem, kid<<8|0x77, 0x100000ffa)
	link := &testLink{}
	m.SetPacketLink(link)
	return m, mem, link, uid, pd, mid, kid, rqn, tid
}
func registeredKeyInput(uid uint16, pd, mid uint32) []byte {
	in := steeringRequest(uid, 272)
	in[12] = 0xc0
	for name, v := range map[string]uint64{"pd": uint64(pd), "qpn": 0xffffff, "lw": 1, "lr": 1, "access_mode_1_0": 1, "mkey_7_0": 0x77, "start_addr": 0x100000000, "len": 8192, "log_page_size": 12, "translations_octword_size": 1} {
		set(in[16:80], "mkc", name, v)
	}
	binary.BigEndian.PutUint32(in[96:], 1)
	binary.BigEndian.PutUint32(in[100:], mid)
	return in
}
func postOwnedReceive(mem *memory, key uint32, address uint64) {
	binary.BigEndian.PutUint32(mem.data[0x52000:], 2048)
	binary.BigEndian.PutUint32(mem.data[0x52004:], key)
	binary.BigEndian.PutUint64(mem.data[0x52008:], address)
	binary.BigEndian.PutUint32(mem.data[0x32000:], 1)
}
func TestOwnedReceiveNoncontiguousDMA(t *testing.T) {
	m, mem, link, _, _, _, _, _, _ := ownedReceiveFixture(t)
	frame := ethernetFrame()
	link.rx = append(link.rx, frame)
	if err := m.HandleEvents(); err != nil {
		t.Fatal(err)
	}
	if mem.data[0x4003f] != 0x20 || !bytes.Equal(mem.data[0x60ffa:0x61000], frame[:6]) || !bytes.Equal(mem.data[0x64000:0x64000+len(frame)-6], frame[6:]) || !allZero(mem.data[0x61000:0x61040]) {
		t.Fatal("owned receive did not translate noncontiguous pages")
	}
}

func TestOwnedReceiveProtectionPreflight(t *testing.T) {
	for _, bad := range []string{"read_only_page", "read_only_key", "outside", "overflow", "wrong_tag", "stale", "foreign_pd", "kernel_pa"} {
		t.Run(bad, func(t *testing.T) {
			m, mem, link, uid, pd, mid, kid, _, _ := ownedReceiveFixture(t)
			key, address := kid<<8|0x77, uint64(0x100000ffa)
			switch bad {
			case "read_only_page":
				m.userMemory[mid].pages[1] &^= 2
			case "read_only_key":
				set(m.mkeys[kid], "mkc", "lw", 0)
			case "outside":
				address = 0x100001ff0
			case "overflow":
				address = ^uint64(0) - 8
			case "wrong_tag":
				key ^= 1
			case "stale":
				destroy := steeringRequest(uid, 16)
				binary.BigEndian.PutUint32(destroy[8:], kid)
				mustCommand(t, m, 0x202, destroy)
			case "foreign_pd":
				other := mustCommand(t, m, 0x800, steeringRequest(uid, 16))
				set(m.mkeys[kid], "mkc", "pd", uint64(other))
			case "kernel_pa":
				in := make([]byte, 272)
				for name, v := range map[string]uint64{"pd": uint64(pd), "qpn": 0xffffff, "lr": 1, "lw": 1, "length64": 1, "mkey_7_0": 0x44} {
					set(in[16:80], "mkc", name, v)
				}
				key = mustCommand(t, m, 0x200, in)<<8 | 0x44
				address = 0x60000
			}
			postOwnedReceive(mem, key, address)
			link.rx = append(link.rx, ethernetFrame())
			if err := m.HandleEvents(); err != nil {
				t.Fatal(err)
			}
			if mem.data[0x4003f] != 0xe0 || mem.data[0x40037] != 4 || !allZero(mem.data[0x60000:0x65000]) {
				t.Fatal("protection error wrote memory or returned incorrect CQE")
			}
		})
	}
}

func TestOwnedReceiveRegistrationAuthorityAndLifetime(t *testing.T) {
	m, _, _, uid, pd, mid, kid, rqn, tid := ownedReceiveFixture(t)
	other := steeringUID(t, m)
	in := registeredKeyInput(uid, pd, mid)
	for _, at := range []int{4, 8, 13, 80, 96, 100, 104, 111, 112, 271} {
		bad := bytes.Clone(in)
		bad[at] ^= 0x80
		ownerStatus(t, m, 0x200, bad, 16, 3)
	}
	for _, name := range []string{"length64", "rw", "umr_en", "free", "access_mode_4_2"} {
		bad := bytes.Clone(in)
		set(bad[16:80], "mkc", name, 1)
		ownerStatus(t, m, 0x200, bad, 16, 3)
	}
	for _, field := range []string{"start_addr", "len"} {
		bad := bytes.Clone(in)
		set(bad[16:80], "mkc", field, ^uint64(0))
		ownerStatus(t, m, 0x200, bad, 16, 3)
	}
	foreign := registeredKeyInput(other, pd, mid)
	ownerStatus(t, m, 0x200, foreign, 16, 3)
	otherPD := mustCommand(t, m, 0x800, steeringRequest(other, 16))
	foreign = registeredKeyInput(other, otherPD, mid)
	ownerStatus(t, m, 0x200, foreign, 16, 3)
	for _, owner := range []uint16{0, other} {
		req := steeringRequest(owner, 16)
		binary.BigEndian.PutUint32(req[8:], kid)
		ownerStatus(t, m, 0x201, req, 272, 5)
		ownerStatus(t, m, 0x202, req, 16, 5)
	}
	req := steeringRequest(uid, 16)
	binary.BigEndian.PutUint32(req[8:], mid)
	ownerStatus(t, m, 0xa0a, req, 16, 6)
	binary.BigEndian.PutUint32(req[8:], pd)
	ownerStatus(t, m, 0x801, req, 16, 6)
	binary.BigEndian.PutUint32(req[8:], rqn)
	ownerStatus(t, m, 0x90a, req, 16, 6)
	binary.BigEndian.PutUint32(req[8:], tid)
	ownerStatus(t, m, 0x902, req, 16, 6)
	// Another UID cannot point a TIR at this RQ, or seize the kernel root.
	td := mustCommand(t, m, 0x816, steeringRequest(other, 16))
	tir := steeringRequest(other, 272)
	set(tir[32:], "tirc", "transport_domain", uint64(td))
	set(tir[32:], "tirc", "inline_rqn", uint64(rqn))
	ownerStatus(t, m, 0x900, tir, 16, 3)
	root := steeringRequest(uid, 64)
	binary.BigEndian.PutUint32(root[20:], m.rootTable)
	ownerStatus(t, m, 0x92f, root, 16, 2)
	binary.BigEndian.PutUint32(req[8:], kid)
	mustCommand(t, m, 0x202, req)
	binary.BigEndian.PutUint32(req[8:], mid)
	mustCommand(t, m, 0xa0a, req)
	ownerStatus(t, m, 0x200, in, 16, 3)
	m.resetResources()
	if len(m.registeredKeys) != 0 || len(m.userMemory) != 0 || len(m.mkeys) != 0 {
		t.Fatal("reset retained registered receive memory")
	}
}

func TestOwnedReceiveCQFullDMAErrorAndRecovery(t *testing.T) {
	m, mem, link, uid, _, _, _, rqn, _ := ownedReceiveFixture(t)
	m.cqs[1].producer = 4
	link.rx = append(link.rx, ethernetFrame())
	if err := m.HandleEvents(); err != nil {
		t.Fatal(err)
	}
	if m.objects[resourceKey{0x908, rqn}].consumer != 0 || !allZero(mem.data[0x60000:0x65000]) {
		t.Fatal("full CQ performed receive DMA")
	}
	m.cqs[1].producer = 0
	mem.failWrite = 0x60ffa
	link.rx = append(link.rx, ethernetFrame())
	if err := m.HandleEvents(); err == nil {
		t.Fatal("DMA failure hidden")
	}
	if m.cqs[1].producer != 0 || m.objects[resourceKey{0x908, rqn}].consumer != 0 {
		t.Fatal("DMA failure published completion")
	}
	mem.failWrite = ^uint64(0)
	ready := steeringRequest(uid, 272)
	binary.BigEndian.PutUint32(ready[8:], rqn)
	ready[8] |= 0x30
	mustCommand(t, m, 0x909, ready)
	ready[8] = 0
	set(ready[32:], "rqc", "state", 1)
	mustCommand(t, m, 0x909, ready)
	link.rx = append(link.rx, ethernetFrame(), ethernetFrame())
	if err := m.HandleEvents(); err != nil {
		t.Fatal(err)
	}
	if m.cqs[1].producer != 1 {
		t.Fatal("reset recovery failed or consumed unposted receive")
	}
}
