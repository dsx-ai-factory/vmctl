// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package flint

import (
	"strings"
	"testing"
)

func TestQueryModelsBlueFieldVPD(t *testing.T) {
	output, err := Query("02:00:00:01:00:02")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"FW Version: " + NICVersion,
		"Part Number: VM-NICO-DPU",
		"Description: " + Model,
		"Product Version: " + Model,
		"Base MAC: 020000010002 1",
	} {
		if !strings.Contains(output, want) {
			t.Fatalf("flint query output is missing %q:\n%s", want, output)
		}
	}
}

func TestQueryRejectsInvalidFactoryMAC(t *testing.T) {
	if _, err := Query("invalid"); err == nil {
		t.Fatal("Query accepted an invalid factory MAC")
	}
}
