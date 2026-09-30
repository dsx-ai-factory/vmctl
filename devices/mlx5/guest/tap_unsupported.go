// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build !linux

package guest

func OpenTAP(uint16, uint16) (PacketPort, error) {
	return nil, failure("Device TAP interfaces require Linux", nil)
}
