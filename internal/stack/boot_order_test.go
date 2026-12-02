// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package stack

import (
	"reflect"
	"strings"
	"testing"

	"github.com/NVIDIA/vmctl/internal/machinespec"
)

func TestBootOrderStackRoundTrip(t *testing.T) {
	for _, prefix := range []string{"vms:\n  host:\n    image: base\n", "version: \"1.0\"\nname: boot-order\nmachines:\n  host:\n    image: base\n"} {
		for _, order := range []string{"", "[network, disk]", "[disk, network]"} {
			field := ""
			var want []string
			if order != "" {
				field = "    boot_order: " + order + "\n"
				want = strings.Split(strings.Trim(order, "[]"), ", ")
			}
			config, err := decode("/tmp/boot-order/vm.yaml", []byte(prefix+field))
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(config.VMs["host"].BootOrder, want) {
				t.Fatalf("decoded=%v want=%v", config.VMs["host"].BootOrder, want)
			}
			encoded, err := Marshal(config)
			if err != nil {
				t.Fatal(err)
			}
			roundtrip, err := decode("/tmp/boot-order/vm.yaml", encoded)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(roundtrip.VMs["host"].BootOrder, want) {
				t.Fatalf("roundtrip=%v want=%v", roundtrip.VMs["host"].BootOrder, want)
			}
		}
		for _, invalid := range []string{"[]", "[network]", "[network, network]", "[disk, media]", "[network, disk, network]", "[true, disk]", "network", "null"} {
			_, err := decode("/tmp/boot-order/vm.yaml", []byte(prefix+"    boot_order: "+invalid+"\n"))
			if err == nil {
				t.Fatalf("accepted boot_order: %s", invalid)
			}
		}
	}
	if got := stackDiffEffectForMachineField(machinespec.FieldBootOrder); got != stackDiffRecreate {
		t.Fatalf("effect=%s", got)
	}
	if got := machineDriftLabel(machinespec.FieldBootOrder); got != "default boot order" {
		t.Fatalf("label=%q", got)
	}
}

func TestBootOrderValidationDoesNotInspectEnvironmentNames(t *testing.T) {
	_, err := decode("/tmp/vm.yaml", []byte("vms:\n  boot_order:\n    image: base\n    env:\n      boot_order:\n        value: literal\n"))
	if err != nil {
		t.Fatal(err)
	}
}
