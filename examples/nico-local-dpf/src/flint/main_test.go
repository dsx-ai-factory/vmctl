// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"errors"
	"os"
	"strings"
	"testing"
)

func TestRunUsesModeledMSTStateForFirmwareVPD(t *testing.T) {
	t.Parallel()
	var output bytes.Buffer
	err := run(
		[]string{"-d", "/dev/mst/mt41692_pciconf0", "q", "full"},
		&output,
		func(path string) ([]byte, error) {
			if path != "/dev/mst/mt41692_pciconf0" {
				t.Fatalf("read path = %q", path)
			}
			return []byte("02:00:00:01:00:02\n"), nil
		},
	)
	if err != nil {
		t.Fatalf("run() error = %v", err)
	}
	for _, want := range []string{"BlueField-3 DPU", "32.47.2682", "Base MAC: 020000010002 1"} {
		if !strings.Contains(output.String(), want) {
			t.Errorf("firmware report is missing %q:\n%s", want, output.String())
		}
	}
}

func TestRunRejectsUnsupportedOperation(t *testing.T) {
	t.Parallel()
	err := run([]string{"burn"}, &bytes.Buffer{}, func(string) ([]byte, error) {
		return nil, errors.New("must not read")
	})
	if err == nil {
		t.Fatal("run() error = nil, want unsupported-operation error")
	}
}

func TestRunRejectsUnknownMSTDevice(t *testing.T) {
	t.Parallel()
	if err := run([]string{"-d", "/dev/mst/unknown", "q", "full"}, &bytes.Buffer{}, os.ReadFile); err == nil {
		t.Fatal("run() error = nil, want unsupported-device error")
	}
}

func TestNativeMSTQueryReadsUplinkIdentity(t *testing.T) {
	var output bytes.Buffer
	err := run([]string{"-d", "/dev/mst/mt41686_pciconf0", "q", "full"}, &output, func(path string) ([]byte, error) {
		if path != "/sys/class/net/p0/address" {
			t.Fatalf("read path = %q", path)
		}
		return []byte("02:00:00:02:00:03\n"), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), "Base MAC: 020000020003 1") {
		t.Fatal(output.String())
	}
}
