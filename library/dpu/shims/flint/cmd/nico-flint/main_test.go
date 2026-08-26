// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestRunUsesDPUFactoryMAC(t *testing.T) {
	var output bytes.Buffer
	err := run(&output, func(name string) string {
		if name == "DPU_FACTORY_MAC" {
			return "02:00:00:01:00:02"
		}
		return ""
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), "Base MAC: 020000010002 1") {
		t.Fatalf("unexpected output:\n%s", output.String())
	}
}
