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

func TestRunRejectsLegacyMSTWithoutReadingState(t *testing.T) {
	if err := run([]string{"-d", "/dev/mst/mt41692_pciconf0", "q", "full"}, &bytes.Buffer{}, func(string) ([]byte, error) {
		t.Fatal("legacy request read firmware state")
		return nil, nil
	}); err == nil {
		t.Fatal("legacy MST query accepted")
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

func TestNativeMSTQueryKeepsFactoryIdentityAcrossUplinkChanges(t *testing.T) {
	for _, live := range []string{"02:11:22:33:44:55", "02:aa:bb:cc:dd:ee"} {
		var output bytes.Buffer
		err := run([]string{"-d", "/dev/mst/mt41686_pciconf0", "q", "full"}, &output, func(path string) ([]byte, error) {
			switch path {
			case "/run/udev/nico-local/factory-mac":
				return []byte("02:00:00:02:00:02\n"), nil
			case "/sys/class/net/p0/address":
				return []byte(live), nil
			default:
				return nil, os.ErrNotExist
			}
		})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(output.String(), "Base MAC: 020000020002 1") {
			t.Fatalf("factory identity followed live MAC %s: %s", live, output.String())
		}
	}
}

func TestNativeMSTQueryFailsWithoutFactoryIdentity(t *testing.T) {
	err := run([]string{"-d", "/dev/mst/mt41686_pciconf0", "q", "full"}, &bytes.Buffer{}, func(string) ([]byte, error) { return nil, os.ErrNotExist })
	if err == nil || err.Error() != "read DPU factory identity: file does not exist" {
		t.Fatalf("missing identity diagnostic: %v", err)
	}
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing factory identity: %v", err)
	}
}
