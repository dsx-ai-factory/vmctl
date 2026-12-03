// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package cli

import (
	"bytes"
	"testing"
)

func TestHostSetupAcceptsMemlockFlag(t *testing.T) {
	var stdout, stderr bytes.Buffer
	backend := &fakeHostSetup{}
	c := newTestCLI(&stdout, &stderr)
	c.HostSetup = backend
	if code := c.Run(t.Context(), []string{"host", "setup", "--memlock", "32G"}); code != 0 {
		t.Fatalf("host setup rejected memlock: code=%d, stderr=%q", code, stderr.String())
	}
	if backend.setups != 1 {
		t.Fatalf("setup calls = %d", backend.setups)
	}
}
