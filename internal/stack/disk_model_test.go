// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package stack

import (
	"strings"
	"testing"

	"github.com/NVIDIA/vmctl/internal/domain"
	"github.com/NVIDIA/vmctl/internal/machinespec"
)

func TestDiskModelStackRoundTripAndRecreation(t *testing.T) {
	for _, model := range []string{"", "virtio-blk-pci", "nvme"} {
		t.Run(model, func(t *testing.T) {
			field := ""
			if model != "" {
				field = "    disk_model: " + model + "\n"
			}
			config, err := decode("/tmp/disk-model.yaml", []byte("version: \"0.6\"\nvms:\n  dpu:\n    image: base\n"+field))
			if err != nil {
				t.Fatal(err)
			}
			data, err := Marshal(config)
			if err != nil {
				t.Fatal(err)
			}
			loaded, err := decode("/tmp/normalized.yaml", data)
			if err != nil || loaded.VMs["dpu"].DiskModel != model {
				t.Fatalf("round trip model = %q, error = %v", loaded.VMs["dpu"].DiskModel, err)
			}
			if domain.EffectiveDiskModel(model) == "" {
				t.Fatal("missing effective disk model")
			}
		})
	}
	if effect := stackDiffEffectForMachineField(machinespec.FieldDiskModel); effect != stackDiffRecreate {
		t.Fatalf("disk change effect = %q, want recreation", effect)
	}
}

func TestDiskModelStackRejectsInvalidValues(t *testing.T) {
	for _, value := range []string{"bogus", "true", "42", "null", "''", "[]", "{}", "' nvme'", "'nvme,drive=other'"} {
		t.Run(value, func(t *testing.T) {
			_, err := decode("/tmp/disk-model.yaml", []byte("vms:\n  dpu:\n    image: base\n    disk_model: "+value+"\n"))
			if err == nil {
				t.Fatal("invalid disk model accepted")
			}
			if !strings.Contains(err.Error(), "disk_model") && !strings.Contains(err.Error(), "disk model") {
				t.Fatalf("error does not identify disk model: %v", err)
			}
		})
	}
}
