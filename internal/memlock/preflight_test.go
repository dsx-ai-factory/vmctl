// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT
package memlock

import "testing"

func TestGuestMemoryLimit(t *testing.T) {
	for _, limit := range []uint64{1024 << 20, 2048 << 20, ^uint64(0)} {
		if err := CheckGuestMemory(1024, limit); err != nil {
			t.Fatal(err)
		}
	}
	want := "locked-memory limit cannot cover passthrough guest RAM\n  guest RAM MiB: 1024\n  locked-memory limit bytes: 8388608\n  hint: use vm host setup --memlock to configure an allowance above guest RAM, activate the user-manager limit, and rerun vm setup"
	err := CheckGuestMemory(1024, 8<<20)
	if err == nil || err.Error() != want {
		t.Fatalf("got %v; want %s", err, want)
	}
	if err := CheckGuestMemory(int(^uint(0)>>1), ^uint64(0)); err == nil {
		t.Fatal("overflow accepted")
	}
}
