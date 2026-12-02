// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package pciplan

import (
	"fmt"
	"testing"
)

func TestPhysicalFunctionGroupPlacement(t *testing.T) {
	for _, platform := range []string{"q35", "virt"} {
		for _, partial := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/partial=%t", platform, partial), func(t *testing.T) {
				devices := []Device{{ID: "graphics", Group: "gpu"}, {ID: "audio", Group: "gpu"}, {ID: "other"}}
				if partial {
					devices[1].Requested = "0000:03:00.1"
				}
				layout, err := PlanForPlatform("node", devices, nil, platform)
				if err != nil {
					t.Fatal(err)
				}
				gpu, err := layout.Lookup("graphics")
				if err != nil {
					t.Fatal(err)
				}
				audio, err := layout.Lookup("audio")
				if err != nil {
					t.Fatal(err)
				}
				other, err := layout.Lookup("other")
				if err != nil {
					t.Fatal(err)
				}
				if gpu.Address.Function != 0 || audio.Address.Function != 1 || gpu.Address.Bus != audio.Address.Bus || gpu.Address.Slot != audio.Address.Slot || other.Address.Bus == gpu.Address.Bus {
					t.Fatalf("bad grouping: %+v", layout.Devices)
				}
				// Saved placement remains stable even when caller order changes.
				devices[0], devices[1] = devices[1], devices[0]
				restored, err := PlanForPlatform("node", devices, layout, platform)
				if err != nil {
					t.Fatal(err)
				}
				for _, expected := range layout.Devices {
					actual, err := restored.Lookup(expected.ID)
					if err != nil {
						t.Fatal(err)
					}
					if actual.Address != expected.Address {
						t.Fatalf("moved %s on restore", expected.ID)
					}
				}
			})
		}
	}
}

func TestPhysicalFunctionGroupSpillsToAnotherSlot(t *testing.T) {
	var devices []Device
	for i := 0; i < 9; i++ {
		devices = append(devices, Device{ID: fmt.Sprint(i), Group: "bundle"})
	}
	layout, err := Plan("node", devices, nil)
	if err != nil {
		t.Fatal(err)
	}
	for i, d := range layout.Devices {
		if d.Address.Function != i%8 {
			t.Fatalf("bad function: %+v", d)
		}
		if i < 8 && d.Address.Bus != layout.Devices[0].Address.Bus {
			t.Fatal("split first slot")
		}
	}
	if layout.Devices[8].Address.Bus == layout.Devices[0].Address.Bus {
		t.Fatal("ninth function did not get a new slot")
	}
}

func TestPhysicalFunctionGroupFillsEachRequiredFunctionZero(t *testing.T) {
	devices := []Device{{ID: "a", Group: "bundle", Requested: "0000:03:00.1"}, {ID: "b", Group: "bundle", Requested: "0000:04:00.1"}, {ID: "c", Group: "bundle"}, {ID: "d", Group: "bundle"}}
	layout, err := Plan("node", devices, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"c", "d"} {
		member, err := layout.Lookup(id)
		if err != nil {
			t.Fatal(err)
		}
		if member.Address.Function != 0 {
			t.Fatalf("did not fill function zero: %+v", member)
		}
	}
}

func TestRemovedFunctionZeroExplainsSavedPlacement(t *testing.T) {
	devices := []Device{{ID: "graphics", Group: "gpu"}, {ID: "audio", Group: "gpu"}}
	previous, err := Plan("node", devices, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = Plan("node", devices[1:], previous)
	want := "PCI function zero is missing\n  machine: node\n  device: audio\n  expected PCI address: 0000:01:00.0\n  hint: restore the removed function-zero member or recreate the machine to rebuild its saved PCI layout"
	if err == nil || err.Error() != want {
		t.Fatalf("got %v; want %s", err, want)
	}
}
