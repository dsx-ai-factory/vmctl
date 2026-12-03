// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT
package native

// #include <stdint.h>
import "C"

// VMDeviceI2CTransfer1 uses stable opcodes independent of the QEMU event enum.
// Start/write return zero for ACK, one for NACK. Read returns an unsigned byte.
//
//export VMDeviceI2CTransfer1
func VMDeviceI2CTransfer1(handle C.uint64_t, operation C.uint32_t, value C.uint8_t) C.uint32_t {
	i := instance(handle)
	i.callbackMu.Lock()
	defer i.callbackMu.Unlock()
	model, ok := i.Model.(*attachedModel)
	if !ok || model.i2c == nil {
		return 1
	}
	switch operation {
	case 0, 1:
		if !model.i2c.Start(operation == 1) {
			return 1
		}
	case 2:
		if !model.i2c.Write(byte(value)) {
			return 1
		}
	case 3:
		return C.uint32_t(model.i2c.Read())
	case 4:
		model.i2c.NACK()
	case 5:
		model.i2c.Stop()
	default:
		return 1
	}
	return 0
}
