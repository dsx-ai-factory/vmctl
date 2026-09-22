// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package device

import "context"

// HostEvent describes VM power behavior, independently of PCI function reset,
// guest software, peer connectivity, or guest readiness.
type HostEvent string

const (
	HostPowerOn HostEvent = "power_on"
	HostReset   HostEvent = "reset"
)

// ChipPower is a daemon-owned capability for one locally attached chip VM.
// It remains usable while that VM is off. It cannot address other machines.
type ChipPower interface {
	// EnsureOn starts an off chip with its existing configuration. A running or
	// paused chip is unchanged. Success means the power operation completed,
	// not that the guest is ready. Cancellation interrupts pending work.
	EnsureOn(context.Context) error
}
