// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build !linux

package guest

import "context"

type InterruptWaiter struct{}

func OpenInterruptWaiter(context.Context, string) (*InterruptWaiter, error) {
	return nil, failure("Device interrupt waits require Linux", nil)
}
func (*InterruptWaiter) Wait(context.Context, *PacketBackend) error {
	return failure("Device interrupt waits require Linux", nil)
}
func (*InterruptWaiter) Close() error { return nil }
