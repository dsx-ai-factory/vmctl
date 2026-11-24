// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT
package memlock

import "testing"

func TestParse(t *testing.T) {
	for _, tc := range []struct {
		input, want string
		bytes       uint64
	}{{"", "", 0}, {"infinity", "infinity", 0}, {"32G", "32G", 32 << 30}, {"0032M", "32M", 32 << 20}, {"1K", "1K", 1024}} {
		got, bytes, err := Parse(tc.input)
		if err != nil || got != tc.want || bytes != tc.bytes {
			t.Fatalf("Parse(%q) = %q, %d, %v", tc.input, got, bytes, err)
		}
	}
	for _, input := range []string{"0G", "-1G", "1.5G", "32GB", "32G\nExecStart=/bin/false", " 32G", "999999999T", "32", "+32G"} {
		if _, _, err := Parse(input); err == nil {
			t.Fatalf("accepted %q", input)
		}
	}
	_, _, err := Parse("0G")
	want := "locked-memory limit is invalid\n  received limit: 0G\n  hint: use a positive whole number with K, M, G, or T (for example 32G), infinity, or an empty value to leave configuration unchanged"
	if err.Error() != want {
		t.Fatalf("got %q, want %q", err.Error(), want)
	}
}
