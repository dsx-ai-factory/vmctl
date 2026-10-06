// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package bootselection validates runtime boot intent independently of device
// enumeration and the persistent machine specification.
package bootselection

import (
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/domain"
)

func ValidateMedia(machine domain.Machine, selection domain.MediaBootSelection) error {
	for _, attached := range machine.Volumes {
		if attached.VolumeID != selection.MediaID {
			continue
		}
		if attached.Type != domain.VolumeTypeMedia || !attached.ReadOnly ||
			attached.OwnerBMCID != selection.BMCID || attached.OwnerTargetID != machine.ID ||
			attached.ContentSHA256 != selection.SHA256 || selection.SHA256 == "" || selection.BMCID == "" {
			return &diagnostic.Error{Code: diagnostic.CodeConflict,
				Summary: "selected boot media identity or ownership changed",
				Fields:  []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "media ID", Value: selection.MediaID}},
				Hint:    "clear the pending boot selection, then select the intended inserted media again"}
		}
		return nil
	}
	return &diagnostic.Error{Code: diagnostic.CodeConflict,
		Summary: "selected boot media is no longer inserted",
		Fields:  []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "media ID", Value: selection.MediaID}},
		Hint:    "insert the selected media again or clear the pending boot selection"}
}
