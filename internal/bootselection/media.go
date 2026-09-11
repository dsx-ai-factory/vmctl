// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package bootselection validates runtime boot intent independently of device
// enumeration and the persistent machine specification.
package bootselection

import (
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/domain"
)

func AwaitingReview(machine domain.Machine) bool {
	return machine.Runtime != nil && machine.MediaBootAttempt != nil &&
		machine.MediaBootAttempt.Generation == machine.Runtime.Generation && machine.MediaBootAttempt.State == domain.MediaBootUncertain
}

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

func Uncertain(machine domain.Machine) error {
	fields := []diagnostic.Field{{Label: "machine", Value: machine.Name}}
	if attempt := machine.MediaBootAttempt; attempt != nil {
		fields = append(fields, diagnostic.Field{Label: "media ID", Value: attempt.Selection.MediaID},
			diagnostic.Field{Label: "runtime generation", Value: attempt.Generation})
	}
	return &diagnostic.Error{Code: diagnostic.CodeConflict,
		Summary: "media boot start outcome is uncertain", Fields: fields,
		Hint: "inspect the target console; use BMC ForceOff before explicitly selecting media again if another attempt is required"}
}
