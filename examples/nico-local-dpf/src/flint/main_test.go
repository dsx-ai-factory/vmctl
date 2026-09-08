// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

func TestRunUsesProductSerialForFirmwareVPD(t *testing.T) {
	t.Parallel()
	var output bytes.Buffer
	err := run(
		[]string{"-d", "/dev/mst/mt41692_pciconf0", "q", "full"},
		&output,
		func(string) string { return "" },
		func(path string) ([]byte, error) {
			if path != "/sys/class/dmi/id/product_serial" {
				t.Fatalf("read path = %q", path)
			}
			return []byte("MT020000010003\n"), nil
		},
	)
	if err != nil {
		t.Fatalf("run() error = %v", err)
	}
	for _, want := range []string{"BlueField-3 DPU", "32.47.2682", "Base MAC: 020000010003 1"} {
		if !strings.Contains(output.String(), want) {
			t.Errorf("firmware report is missing %q:\n%s", want, output.String())
		}
	}
}

func TestRunRejectsUnsupportedOperation(t *testing.T) {
	t.Parallel()
	err := run([]string{"burn"}, &bytes.Buffer{}, func(string) string { return "" }, func(string) ([]byte, error) {
		return nil, errors.New("must not read")
	})
	if err == nil {
		t.Fatal("run() error = nil, want unsupported-operation error")
	}
}

func TestMACFromSerialRejectsInvalidSerial(t *testing.T) {
	t.Parallel()
	if _, err := macFromSerial("not-a-mac"); err == nil {
		t.Fatal("macFromSerial() error = nil, want error")
	}
}
