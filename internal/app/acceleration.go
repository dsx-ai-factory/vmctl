// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"github.com/nvidia-dev/vmctl/internal/acceleration"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
)

func acceleratorPolicy(value string) (acceleration.Policy, error) {
	policy, err := acceleration.Parse(value)
	if err != nil {
		return "", &diagnostic.Error{
			Code: diagnostic.CodeInvalidInput, Summary: "machine accelerator policy is invalid",
			Fields: []diagnostic.Field{
				{Label: "received accelerator", Value: value},
				{Label: "supported accelerators", Value: "auto, kvm, tcg"},
			},
			Cause: err,
		}
	}
	return policy, nil
}
