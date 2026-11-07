// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package domain

import "github.com/NVIDIA/vmctl/internal/diagnostic"

const DefaultDiskModel = "virtio-blk-pci"

// EffectiveDiskModel preserves the frontend of registrations predating this field.
func EffectiveDiskModel(model string) string {
	if model == "" {
		return DefaultDiskModel
	}
	return model
}

func ValidateDiskModel(machine, model string) error {
	switch EffectiveDiskModel(model) {
	case DefaultDiskModel, "nvme":
		return nil
	default:
		return &diagnostic.Error{
			Code: diagnostic.CodeInvalidInput, Summary: "primary disk model is not supported",
			Fields: []diagnostic.Field{
				{Label: "machine", Value: machine},
				{Label: "received disk model", Value: model},
				{Label: "supported disk models", Value: "virtio-blk-pci, nvme"},
			},
		}
	}
}
