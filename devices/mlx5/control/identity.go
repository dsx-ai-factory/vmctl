// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package control

// SerialLength is the fixed wire length of a factory-generated board serial:
// the VM prefix followed by 96 random bits encoded as uppercase hexadecimal.
const SerialLength = 26

func ValidSerial(serial string) bool {
	if len(serial) != SerialLength || serial[:2] != "VM" {
		return false
	}
	for _, value := range serial[2:] {
		if !((value >= '0' && value <= '9') || (value >= 'A' && value <= 'F')) {
			return false
		}
	}
	return true
}
