// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package app

import "github.com/nvidia-dev/vmctl/internal/domain"

func testPendingNetwork(machine domain.Machine) bool {
	return machine.BootSetting != nil && machine.BootSetting.Option.Source == domain.BootNetwork
}
