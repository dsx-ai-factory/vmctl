// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package bootselection

import (
	"strings"
	"testing"

	"github.com/nvidia-dev/vmctl/internal/domain"
)

func TestValidateExactMediaIdentity(t *testing.T) {
	selection := domain.MediaBootSelection{MediaID: "installer", SHA256: strings.Repeat("a", 64), BMCID: "bmc"}
	attached := domain.VolumeAttachment{VolumeID: selection.MediaID, Type: domain.VolumeTypeMedia, ReadOnly: true,
		OwnerBMCID: selection.BMCID, OwnerTargetID: "target", ContentSHA256: selection.SHA256}
	for _, tc := range []struct {
		name    string
		mutate  func(*domain.VolumeAttachment)
		missing bool
	}{
		{name: "valid"},
		{name: "replaced content", mutate: func(v *domain.VolumeAttachment) { v.ContentSHA256 = strings.Repeat("b", 64) }},
		{name: "another BMC", mutate: func(v *domain.VolumeAttachment) { v.OwnerBMCID = "other" }},
		{name: "another target", mutate: func(v *domain.VolumeAttachment) { v.OwnerTargetID = "other" }},
		{name: "writable", mutate: func(v *domain.VolumeAttachment) { v.ReadOnly = false }},
		{name: "data volume", mutate: func(v *domain.VolumeAttachment) { v.Type = domain.VolumeTypeData }},
		{name: "same slot different media", missing: true, mutate: func(v *domain.VolumeAttachment) { v.VolumeID = "replacement" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			volume := attached
			if tc.mutate != nil {
				tc.mutate(&volume)
			}
			machine := domain.Machine{ID: "target", Name: "node", Volumes: []domain.VolumeAttachment{{VolumeID: "unrelated"}, volume}}
			err := ValidateMedia(machine, selection)
			if tc.mutate == nil {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			want := "selected boot media identity or ownership changed\n  machine: node\n  media ID: installer\n  hint: clear the pending boot selection, then select the intended inserted media again"
			if tc.missing {
				want = "selected boot media is no longer inserted\n  machine: node\n  media ID: installer\n  hint: insert the selected media again or clear the pending boot selection"
			}
			if err == nil || err.Error() != want {
				t.Fatalf("error = %v, want %s", err, want)
			}
		})
	}
}

func TestUncertainDiagnostic(t *testing.T) {
	err := Uncertain(domain.Machine{Name: "node", MediaBootAttempt: &domain.MediaBootAttempt{
		Selection: domain.MediaBootSelection{MediaID: "installer"}, Generation: "generation"}})
	want := "media boot start outcome is uncertain\n  machine: node\n  media ID: installer\n  runtime generation: generation\n  hint: inspect the target console; use BMC ForceOff before explicitly selecting media again if another attempt is required"
	if err.Error() != want {
		t.Fatalf("error = %q, want %q", err, want)
	}
}
