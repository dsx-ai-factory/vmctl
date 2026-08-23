// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package network

func BridgeNameForID(id string) string {
	return interfaceName("vmb", id)
}
