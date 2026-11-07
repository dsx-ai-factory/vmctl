// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package machinespec

import (
	"testing"

	"github.com/NVIDIA/vmctl/internal/domain"
)

func TestDiskModelResolutionAndLegacyDrift(t *testing.T) {
	for _, model := range []string{"", "virtio-blk-pci", "nvme"} {
		spec, err := Resolve(Input{Name: "dpu", Overrides: Overrides{DiskModel: model, Source: SourceStack}})
		if err != nil || spec.DiskModel != model {
			t.Fatalf("resolve %q = %#v, %v", model, spec, err)
		}
		if model != "" && spec.Provenance.Fields[FieldDiskModel] != SourceStack {
			t.Fatal("disk model provenance lost")
		}
	}
	spec := ResolvedMachineSpec{DiskModel: "virtio-blk-pci"}
	if differences := MachineDifferences(spec, domain.Machine{}); len(differences) != 0 {
		t.Fatalf("legacy default needs recreation: %v", differences)
	}
	spec.DiskModel = "nvme"
	if field, changed := FirstMachineDifference(spec, domain.Machine{}); !changed || field != FieldDiskModel {
		t.Fatalf("NVMe change = %q/%t", field, changed)
	}
	_, err := Resolve(Input{Name: "dpu", Overrides: Overrides{DiskModel: "nvme,drive=other"}})
	want := "primary disk model is not supported\n  machine: dpu\n  received disk model: nvme,drive=other\n  supported disk models: virtio-blk-pci, nvme"
	if err == nil || err.Error() != want {
		t.Fatalf("invalid model error = %v, want %s", err, want)
	}
}
