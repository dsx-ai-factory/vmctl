// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package domain

import (
	"reflect"
	"testing"
)

func TestNativePCIBuses(t *testing.T) {
	for _, tc := range []struct {
		name      string
		addresses []string
		want      []int
	}{
		{"legacy", []string{"", ""}, nil},
		{"later reservation", []string{"", "0000:01:00.0", ""}, []int{2, 1, 3}},
		{"DPF", []string{"", "0000:03:00.0", "", ""}, []int{1, 3, 2, 4}},
		{"multifunction", []string{"0000:01:00.1", "", "0000:01:00.0", "0000:01:00.7"}, []int{1, 2, 1, 1}},
		{"highest", []string{"0000:0d:00.0", ""}, []int{13, 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := NativePCIBuses(tc.addresses)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("buses=%v want %v", got, tc.want)
			}
		})
	}
}

func TestNativePCIAddressDiagnostics(t *testing.T) {
	for _, address := range []string{"03:00.0", "0001:03:00.0", "0000:00:00.0", "0000:0e:00.0", "0000:03:01.0", "0000:03:00.8", "0000:0D:00.0", " 0000:03:00.0"} {
		_, err := NativePCIBuses([]string{address})
		want := "native PCI address is unsupported\n  PCI address: " + address + "\n  hint: use an address from 0000:01:00.0 through 0000:0d:00.7 with function zero present on each bus, or omit pci_address for automatic placement"
		if err == nil || err.Error() != want {
			t.Fatalf("error=%v want %s", err, want)
		}
	}
	_, err := NativePCIBuses([]string{"0000:03:00.0", "", "0000:03:00.0"})
	want := "native PCI address is assigned more than once\n  PCI address: 0000:03:00.0\n  hint: choose a different pci_address for each device in the VM"
	if err == nil || err.Error() != want {
		t.Fatalf("error=%v want %s", err, want)
	}
	addresses := make([]string, 14)
	addresses[13] = "0000:01:00.0"
	_, err = NativePCIBuses(addresses)
	want = "native PCI address capacity is exhausted\n  hint: reduce native device attachments to at most 13 per VM"
	if err == nil || err.Error() != want {
		t.Fatalf("error=%v want %s", err, want)
	}
}

func TestNativePCIMissingFunctionZero(t *testing.T) {
	_, err := NativePCIBuses([]string{"", "0000:02:00.1"})
	want := "native PCI function zero is missing\n  PCI address: 0000:02:00.0\n  hint: assign function zero explicitly before using other functions on the same bus"
	if err == nil || err.Error() != want {
		t.Fatalf("error=%v want %s", err, want)
	}
}
