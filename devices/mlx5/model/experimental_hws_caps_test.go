// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import "testing"

func TestExperimentalHWSSetCapabilityRoundTrip(t *testing.T) {
	m, _ := sfManager(t)
	m.initialized = false
	query := make([]byte, 16)
	query[7] = 1
	caps := firmware(t, m, 0x100, query, 4112)
	in := make([]byte, 4112)
	copy(in[16:], caps[16:])
	set(in[16:], "cmd_hca_cap", "drain_sigerr", 1)
	ownerStatus(t, m, 0x109, in, 16, 0)
	before := m.caps
	set(in[16:], "cmd_hca_cap", "shared_object_to_user_object_allowed", 0)
	ownerStatus(t, m, 0x109, in, 16, 3)
	if m.caps != before {
		t.Fatal("failed SET mutated capabilities")
	}
}
