// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT
package domain

import (
	"fmt"
	"github.com/NVIDIA/vmctl/pkg/device"
)

// I2CBindings tracks target addresses claimed on one machine.
type I2CBindings map[device.I2CTarget]string

func (b I2CBindings) Claim(board, binding, pciAddress string, target device.I2CTarget) error {
	if board != BlueFieldBMCBoard || target.Bus > 15 {
		return fmt.Errorf("attachment %q requires I2C bus %d unavailable on board %q", binding, target.Bus, board)
	}
	if pciAddress != "" {
		return fmt.Errorf("I2C attachment %q cannot specify PCI address %s", binding, pciAddress)
	}
	if target.Address < 8 || target.Address > 0x77 {
		return fmt.Errorf("attachment %q has invalid I2C address %#x", binding, target.Address)
	}
	owner := b[target]
	switch target {
	case device.I2CTarget{Bus: 7, Address: 0x50}, device.I2CTarget{Bus: 8, Address: 0x4d}:
		owner = "onboard device"
	}
	if owner != "" {
		return fmt.Errorf("I2C attachment %q conflicts with %q on bus %d at address %#x", binding, owner, target.Bus, target.Address)
	}
	b[target] = binding
	return nil
}
