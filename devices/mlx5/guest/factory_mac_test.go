// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package guest

import (
	"github.com/nvidia-dev/vmctl/devices/mlx5/firmware"
	"testing"
)

func TestConfigurationReadsFactoryMAC(t *testing.T) {
	registers := snapshotRegisters{firmware.Identity: firmware.Signature, firmware.State: 1, firmware.Generation: 1, firmware.Mode: 2, firmware.DeviceID: 123, firmware.FactoryMAC: 0x020001000002}
	setSnapshotSerial(registers)
	c, err := ReadConfiguration(registers)
	if err != nil {
		t.Fatal(err)
	}
	if c.MAC(0) != ([6]byte{2, 0, 0, 1, 0, 2}) {
		t.Fatalf("wrong MAC: %x", c.MAC(0))
	}
	for _, invalid := range []uint64{0x1000000000000, 0x020001000003} {
		registers[firmware.FactoryMAC] = invalid
		if _, err := ReadConfiguration(registers); err == nil {
			t.Fatal("invalid MAC accepted")
		}
	}
}
