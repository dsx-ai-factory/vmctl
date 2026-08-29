// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"testing"
	"time"
)

func TestStackMachineStartAllowsManagedImageVerification(t *testing.T) {
	if stackMachineStartTimeout != 2*time.Minute {
		t.Fatalf("stack machine start timeout = %s, want 2m for managed image verification", stackMachineStartTimeout)
	}
}
