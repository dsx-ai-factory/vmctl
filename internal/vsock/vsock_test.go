// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package vsock

import "testing"

func TestCIDForIDIsStableAndNotReserved(t *testing.T) {
	a := CIDForID("aaaaaaaa-0000-4000-8000-000000000000")
	b := CIDForID("aaaaaaaa-0000-4000-8000-000000000000")
	c := CIDForID("bbbbbbbb-0000-4000-8000-000000000000")
	if a != b || a == c || a < 3 || c < 3 {
		t.Fatalf("unexpected CIDs: %d %d %d", a, b, c)
	}
}
