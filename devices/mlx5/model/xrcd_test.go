// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"encoding/binary"
	"testing"
)

func TestRawEthernetXRCDLifecycle(t *testing.T) {
	m, _ := newTestModel(t)
	caps := m.maximumCaps()
	if get(caps[:], "cmd_hca_cap", "xrc") != 1 || get(caps[:], "cmd_hca_cap", "roce") != 0 {
		t.Fatal("raw Ethernet must expose domain resources without enabling RoCE")
	}
	if out := firmware(t, m, 0x80e, make([]byte, 16), 16); out[0] != 4 {
		t.Fatal("allocated before HCA init")
	}
	m.initialized = true
	ids := make(map[uint32]bool)
	for range 63 {
		out := firmware(t, m, 0x80e, make([]byte, 16), 16)
		id := binary.BigEndian.Uint32(out[8:12])
		if out[0] != 0 || id == 0 || ids[id] {
			t.Fatalf("allocation=%x", out)
		}
		ids[id] = true
	}
	if out := firmware(t, m, 0x80e, make([]byte, 16), 16); out[0] != 0xf {
		t.Fatal("unbounded XRCD allocation")
	}
	in := make([]byte, 16)
	binary.BigEndian.PutUint32(in[8:12], 1)
	if out := firmware(t, m, 0x80f, in, 16); out[0] != 0 {
		t.Fatalf("deallocation=%x", out)
	}
	if out := firmware(t, m, 0x80f, in, 16); out[0] != 5 {
		t.Fatal("double deallocation accepted")
	}
	if out := firmware(t, m, 0x80e, make([]byte, 16), 16); out[0] != 0 || binary.BigEndian.Uint32(out[8:12]) != 1 {
		t.Fatal("freed domain not reused")
	}
	invalid := make([]byte, 16)
	invalid[3] = 1
	if out := firmware(t, m, 0x80e, invalid, 16); out[0] != 3 {
		t.Fatal("unmodeled UID accepted")
	}
	m.Reset()
	if len(m.resources) != 0 {
		t.Fatal("reset retained XRCD resources")
	}
	// A domain handle alone cannot create an RDMA queue pair.
	m.initialized = true
	if out := firmware(t, m, 0x500, make([]byte, 280), 16); out[0] != 3 {
		t.Fatal("unimplemented QP transport accepted")
	}
}

func TestRawEthernetPKeyInventory(t *testing.T) {
	m, _ := newTestModel(t)
	m.initialized = true
	for _, index := range []uint16{0, 1, 127, 128, 0xffff} {
		in := make([]byte, 16)
		binary.BigEndian.PutUint16(in[14:], index)
		size := 20
		if index == 0xffff {
			size = 528
		}
		out := firmware(t, m, 0x765, in, size)
		if index == 128 {
			if out[0] != 3 {
				t.Fatal("out-of-range PKey accepted")
			}
			continue
		}
		want := uint16(0)
		if index == 0 || index == 0xffff {
			want = 0xffff
		}
		if out[0] != 0 || binary.BigEndian.Uint16(out[18:20]) != want {
			t.Fatalf("index=%d response=%x", index, out)
		}
		if size > 20 && !allZero(out[20:]) {
			t.Fatal("extra PKeys advertised")
		}
	}
	in := make([]byte, 16)
	in[8] = 0x80
	if out := firmware(t, m, 0x765, in, 20); out[0] != 3 {
		t.Fatal("remote PKey query accepted")
	}
	in[8] = 0
	binary.BigEndian.PutUint16(in[14:], 0xffff)
	if out := firmware(t, m, 0x765, in, 20); out[0] != 0x51 {
		t.Fatal("short bulk response accepted")
	}
}

func TestDEVXDiscoveryContextIsolation(t *testing.T) {
	m, _ := newTestModel(t)
	m.initialized = true
	m.enabled = true
	created := firmware(t, m, 0xa04, make([]byte, 64), 16)
	uid := binary.BigEndian.Uint16(created[10:12])
	if created[0] != 0 || uid == 0 {
		t.Fatalf("create=%x", created)
	}
	query := make([]byte, 16)
	binary.BigEndian.PutUint16(query[2:4], uid)
	if out := firmware(t, m, 0x100, query, 4112); out[0] != 0 {
		t.Fatalf("query=%x", out[:16])
	}
	if out := firmware(t, m, 0x80e, query, 16); out[0] != 2 {
		t.Fatal("user context mutated kernel resources")
	}
	destroy := make([]byte, 16)
	binary.BigEndian.PutUint16(destroy[10:12], uid)
	if out := firmware(t, m, 0xa06, destroy, 16); out[0] != 0 {
		t.Fatalf("destroy=%x", out)
	}
	if out := firmware(t, m, 0x100, query, 4112); out[0] != 3 {
		t.Fatal("destroyed context retained access")
	}
	if out := firmware(t, m, 0xa06, destroy, 16); out[0] != 5 {
		t.Fatal("double destroy accepted")
	}
	invalid := make([]byte, 64)
	invalid[19] = 1
	if out := firmware(t, m, 0xa04, invalid, 16); out[0] != 3 {
		t.Fatal("unimplemented capability accepted")
	}
	for range 63 {
		if out := firmware(t, m, 0xa04, make([]byte, 64), 16); out[0] != 0 {
			t.Fatal("context allocation failed early")
		}
	}
	if out := firmware(t, m, 0xa04, make([]byte, 64), 16); out[0] != 0xf {
		t.Fatal("unbounded context allocation")
	}
	m.Reset()
	if len(m.userContexts) != 0 {
		t.Fatal("reset retained contexts")
	}
}

func TestDEVXEnablesKernelSharedCompletionEQ(t *testing.T) {
	m, _ := newTestModel(t)
	m.initialized = true
	m.resources[resourceKey{0x802, 2}] = true
	in := make([]byte, 280)
	binary.BigEndian.PutUint16(in[2:4], 0xffff)
	in[28] = 2
	in[31] = 2
	in[39] = 3
	binary.BigEndian.PutUint64(in[272:], 0x20000)
	out := firmware(t, m, 0x301, in, 16)
	if out[0] != 0 {
		t.Fatalf("shared EQ create=%x", out)
	}
	query := make([]byte, 16)
	binary.BigEndian.PutUint16(query[2:4], 0xffff)
	query[11] = out[11]
	if got := firmware(t, m, 0x303, query, 272); got[0] != 0 {
		t.Fatalf("shared EQ query=%x", got[:16])
	}
	if got := firmware(t, m, 0x302, query, 16); got[0] != 0 {
		t.Fatalf("shared EQ destroy=%x", got)
	}
	if got := firmware(t, m, 0x800, query, 16); got[0] != 3 {
		t.Fatal("reserved shared UID allocated an unrelated resource")
	}
}

func TestDEVXEnablesKernelSharedCounters(t *testing.T) {
	m, _ := newTestModel(t)
	m.initialized = true
	in := make([]byte, 16)
	binary.BigEndian.PutUint16(in[2:4], 0xffff)
	out := firmware(t, m, opAllocQCounter, in, 16)
	if out[0] != 0 {
		t.Fatalf("shared counter=%x", out)
	}
	in[11] = out[11]
	if got := firmware(t, m, opDeallocQCounter, in, 16); got[0] != 0 {
		t.Fatalf("shared counter dealloc=%x", got)
	}
}

func TestDEVXOwnedResources(t *testing.T) {
	for _, op := range []uint16{0x800, 0x802, 0x816} {
		m, _ := newTestModel(t)
		m.initialized = true
		m.enabled = true
		a := firmware(t, m, 0xa04, make([]byte, 64), 16)
		b := firmware(t, m, 0xa04, make([]byte, 64), 16)
		uid := binary.BigEndian.Uint16(a[10:12])
		other := binary.BigEndian.Uint16(b[10:12])
		in := make([]byte, 16)
		binary.BigEndian.PutUint16(in[2:4], uid)
		out := firmware(t, m, op, in, 16)
		if out[0] != 0 {
			t.Fatalf("alloc %x: %x", op, out)
		}
		copy(in[8:12], out[8:12])
		destroy := make([]byte, 16)
		binary.BigEndian.PutUint16(destroy[10:12], uid)
		if got := firmware(t, m, 0xa06, destroy, 16); got[0] != 6 {
			t.Fatal("destroyed context with live resources")
		}
		for _, wrong := range []uint16{0, other} {
			binary.BigEndian.PutUint16(in[2:4], wrong)
			if got := firmware(t, m, op+1, in, 16); got[0] != 5 {
				t.Fatalf("UID %d freed another context's resource: %x", wrong, got)
			}
		}
		binary.BigEndian.PutUint16(in[2:4], uid)
		if got := firmware(t, m, op+1, in, 16); got[0] != 0 {
			t.Fatalf("owner free: %x", got)
		}
		if got := firmware(t, m, op+1, in, 16); got[0] != 5 {
			t.Fatal("double free accepted")
		}
		if got := firmware(t, m, 0xa06, destroy, 16); got[0] != 0 {
			t.Fatalf("destroy: %x", got)
		}
		clear(in[8:12])
		binary.BigEndian.PutUint16(in[2:4], other)
		if got := firmware(t, m, op, in, 16); got[0] != 0 {
			t.Fatalf("reallocation: %x", got)
		}
		m.Reset()
		if len(m.resourceOwners) != 0 {
			t.Fatal("reset retained resource ownership")
		}
	}
}

func TestDEVXTransmitInterfaceOwnership(t *testing.T) {
	m, _ := newTestModel(t)
	m.initialized = true
	m.enabled = true
	context := firmware(t, m, 0xa04, make([]byte, 64), 16)
	uid := binary.BigEndian.Uint16(context[10:12])
	alloc := make([]byte, 16)
	binary.BigEndian.PutUint16(alloc[2:4], uid)
	td := firmware(t, m, 0x816, alloc, 16)
	if td[0] != 0 {
		t.Fatalf("TD: %x", td)
	}
	create := make([]byte, 192)
	binary.BigEndian.PutUint16(create[2:4], uid)
	set(create[32:], "tisc", "transport_domain", uint64(binary.BigEndian.Uint32(td[8:12])))
	tis := firmware(t, m, 0x912, create, 16)
	if tis[0] != 0 {
		t.Fatalf("TIS: %x", tis)
	}
	binary.BigEndian.PutUint16(create[2:4], 0)
	if got := firmware(t, m, 0x912, create, 16); got[0] != 3 {
		t.Fatal("kernel borrowed user TD")
	}
	query := make([]byte, 16)
	copy(query[8:12], tis[8:12])
	for _, op := range []uint16{0x914, 0x915} {
		if got := firmware(t, m, op, query, 192); got[0] != 5 {
			t.Fatal("kernel accessed user TIS")
		}
	}
	binary.BigEndian.PutUint16(query[2:4], uid)
	if got := firmware(t, m, 0x915, query, 192); got[0] != 0 {
		t.Fatalf("query: %x", got)
	}
	copy(alloc[8:12], td[8:12])
	if got := firmware(t, m, 0x817, alloc, 16); got[0] != 6 {
		t.Fatal("freed referenced TD")
	}
	if got := firmware(t, m, 0x914, query, 16); got[0] != 0 {
		t.Fatalf("destroy TIS: %x", got)
	}
	if got := firmware(t, m, 0x817, alloc, 16); got[0] != 0 {
		t.Fatalf("free TD: %x", got)
	}
}
