// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package control

// VPDSize is the client PF's read-only VPD storage capacity. The encoded end
// tag gives consumers the actual record length; the remaining bytes are zero.
const VPDSize = 128

// VPD encodes the validated, persisted identity as standard PCI records.
// Both client attachments cache this snapshot before becoming ready. Device
// serials are immutable; resetting or changing firmware settings preserves it.
func (c Configuration) VPD() [VPDSize]byte {
	const name = "vmctl mlx5 device"
	const part = "VM-MLX5-BF2"
	data := []byte{0x82, byte(len(name)), 0}
	data = append(data, name...)
	const records = 3 + len(part) + 3 + SerialLength + 4
	data = append(data, 0x90, byte(records), 0, 'P', 'N', byte(len(part)))
	data = append(data, part...)
	data = append(data, 'S', 'N', SerialLength)
	data = append(data, c.Serial...)
	data = append(data, 'R', 'V', 1)
	var checksum byte
	for _, value := range data {
		checksum -= value
	}
	data = append(data, checksum, 0x78)
	var vpd [VPDSize]byte
	copy(vpd[:], data)
	return vpd
}
