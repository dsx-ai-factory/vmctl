// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package usage

import "testing"

func TestReferenceLifecycle(t *testing.T) {
	i := New[int, int]()
	i.Set(1, 0)
	i.Set(1, 0)
	i.Set(2, 0)
	i.Remove(1)
	i.Remove(1)
	if !i.Active(0) {
		t.Fatal("removed another source's reference")
	}
	i.Set(2, 3)
	if i.Active(0) || !i.Active(3) {
		t.Fatal("replacement did not transfer usage")
	}
	i.Remove(2)
	if i.Active(3) {
		t.Fatal("last reference retained")
	}
}
