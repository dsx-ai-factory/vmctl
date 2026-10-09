// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import "testing"

func TestUsage(t *testing.T) {
	err := run(nil)
	want := "installer-media arguments are invalid\n  hint: use installer-media template INSTALLER_EFI OUTPUT, installer-media prepare TEMPLATE REQUEST_JSON OUTPUT, or installer-media bfb RAW_DISK INVENTORY_JSON OUTPUT"
	if err == nil || err.Error() != want {
		t.Fatalf("usage diagnostic = %v; want %q", err, want)
	}
}
