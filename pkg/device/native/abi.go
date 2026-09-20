// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package native supplies the vmctl-owned C ABI for native device libraries.
package native

/*
#include <stdint.h>
*/
import "C"

import (
	"log"
	"runtime/cgo"
	"unsafe"

	"github.com/nvidia-dev/vmctl/internal/devicecore"
)

//export VMDeviceABI
func VMDeviceABI() C.uint32_t { return 2 }

//export VMDeviceOpen
func VMDeviceOpen(path *C.char, message *C.char, capacity C.uint32_t) C.uint64_t {
	instance, err := open(C.GoString(path))
	if err != nil {
		if capacity > 0 {
			buffer := unsafe.Slice((*byte)(unsafe.Pointer(message)), int(capacity))
			n := copy(buffer[:len(buffer)-1], err.Error())
			buffer[n] = 0
		}
		return 0
	}
	return C.uint64_t(cgo.NewHandle(instance))
}

func instance(handle C.uint64_t) *devicecore.Instance {
	return cgo.Handle(handle).Value().(*devicecore.Instance)
}

//export VMDeviceRead
func VMDeviceRead(handle C.uint64_t, bar C.uint32_t, offset C.uint64_t, size C.uint32_t) C.uint64_t {
	return C.uint64_t(instance(handle).Read(uint32(bar), uint64(offset), uint32(size)))
}

//export VMDeviceWrite
func VMDeviceWrite(handle C.uint64_t, bar C.uint32_t, offset, value C.uint64_t, size C.uint32_t) {
	instance(handle).Write(uint32(bar), uint64(offset), uint64(value), uint32(size))
}

//export VMDeviceReset
func VMDeviceReset(handle C.uint64_t) { instance(handle).Reset() }

//export VMDeviceIRQ
func VMDeviceIRQ(handle C.uint64_t) C.uint32_t {
	if instance(handle).IRQ() {
		return 1
	}
	return 0
}

//export VMDeviceClose
func VMDeviceClose(handle C.uint64_t) {
	if err := instance(handle).Close(); err != nil {
		log.Printf("vmctl device shutdown: %v", err)
	}
	cgo.Handle(handle).Delete()
}
