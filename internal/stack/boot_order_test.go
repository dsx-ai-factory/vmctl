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
		for _, order := range []string{"", "[{source: network}, {source: disk}]", "[{source: disk}, {source: network}]"} {
			field := ""
			var want []string
			if order != "" {
				field = "    boot_order: " + order + "\n"
				if strings.HasPrefix(order, "[{source: network}") {
					want = []string{"network", "disk"}
				} else {
					want = []string{"disk", "network"}
				}
			}
			config, err := decode("/tmp/boot-order/vm.yaml", []byte(prefix+field))
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(config.VMs["host"].BootOrderSources(), want) {
				t.Fatalf("decoded=%v want=%v", config.VMs["host"].BootOrderSources(), want)
			}
			encoded, err := Marshal(config)
			if err != nil {
				t.Fatal(err)
			}
			roundtrip, err := decode("/tmp/boot-order/vm.yaml", encoded)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(roundtrip.VMs["host"].BootOrderSources(), want) {
				t.Fatalf("roundtrip=%v want=%v", roundtrip.VMs["host"].BootOrderSources(), want)
			}
		}
		for _, invalid := range []string{"[]", "[network, disk]", "[true, disk]", "network", "null",
			"[{source: network}]", "[{source: network}, {source: network}]", "[{source: disk}, {source: media}]",
			"[{source: network}, {source: disk}, {source: network}]", "[{source: true}, {source: disk}]",
			"[{}, {source: disk}]", "[{source: network, nic: eth0}, {source: disk}]", "[{source: network}, null]"} {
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
