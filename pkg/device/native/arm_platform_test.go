// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package native

import (
	"math"
	"testing"
)

func TestArmSMCOnClosedModel(t *testing.T) {
	m := &attachedModel{Setup: &Setup{smc: func(uint32, [7]uint64) [4]uint64 {
		t.Fatal("invoked firmware handler after closing model")
		return [4]uint64{}
	}}}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	if got, want := m.armSMC(0x82000014, [7]uint64{}), [4]uint64{math.MaxUint64}; got != want {
		t.Fatalf("firmware result = %#x, want %#x", got, want)
	}
}
