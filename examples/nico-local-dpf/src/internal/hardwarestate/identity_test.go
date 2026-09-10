// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package hardwarestate

import "testing"

func TestSFLinkIdentityStableAndBounded(t *testing.T) {
	// Also fixes the contract used by the shell topology owner in the slice.
	const key = "pci/0000:03:00.0/229476"
	const want = "nico-sf-9c3d4c3c3b5844a89538a28f3a3438c90d58f966656ca04f2a40eb8d95fb359d"
	if got := SFLinkIdentity(key); got != want || len(got) != 72 {
		t.Fatalf("SFLinkIdentity(%q) = %q, want %q", key, got, want)
	}
	for _, other := range []string{"pci/0000:03:00.1/229476", "pci/0000:03:00.0/229477"} {
		if got := SFLinkIdentity(other); got == want {
			t.Fatalf("identity collision for %q", other)
		}
	}
}
