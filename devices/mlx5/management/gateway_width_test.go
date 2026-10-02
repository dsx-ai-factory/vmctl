// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package management

import "testing"

// iPXE selects a VSC space with a 16-bit PCI configuration write, then reads
// the supported bit through an 8-bit access at offset seven.
func TestGatewayIPXESpaceSelection(t *testing.T) {
	g := NewGateway(nil)
	g.Write(4, 1, 2)
	if got := g.Read(7, 1); got&0x20 == 0 {
		t.Fatalf("16-bit selection did not select supported space: %#x", got)
	}
	g.Write(4, 0xffff, 2)
	if g.Read(7, 1)&0x20 != 0 {
		t.Fatal("unknown space advertised as supported")
	}
}

func TestGatewayPrebootSpaceDispatchAndReset(t *testing.T) {
	g := NewGateway(nil)
	g.Write(4, 4, 2)
	if g.Read(7, 1)&0x20 != 0 {
		t.Fatal("preboot space advertised without implementation")
	}
	var address, value uint32
	g.PrebootRead = func(a uint32) uint32 { address = a; return 1 << 26 }
	g.PrebootWrite = func(a, v uint32) { address, value = a, v }
	if g.Read(7, 1)&0x20 == 0 {
		t.Fatal("preboot space unavailable")
	}
	g.Write(12, g.Read(8, 4), 4)
	g.Write(16, 0x1fc, 4)
	if address != 0x1fc || g.Read(20, 4) != 1<<26 || g.Read(16, 4) != 1<<31|0x1fc {
		t.Fatal("preboot read not completed")
	}
	g.Write(20, 1<<9, 4)
	g.Write(16, 1<<31|0x14, 4)
	if address != 0x14 || value != 1<<9 || g.Read(16, 4) != 0x14 {
		t.Fatal("preboot write not completed")
	}
	g.Reset()
	address = 0
	g.Write(4, 4, 2)
	g.Write(16, 0x1fc, 4)
	if address != 0 {
		t.Fatal("unlocked gateway request reached preboot registers")
	}
}
