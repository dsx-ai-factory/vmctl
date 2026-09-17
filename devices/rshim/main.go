// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Build with -buildmode=c-shared. QEMU loads this after daemonization.
package main

/*
#include <stdint.h>
*/
import "C"

import (
	"log"
	"runtime/cgo"
	"unsafe"

	"github.com/nvidia-dev/vmctl/devices/rshim/model"
	"github.com/nvidia-dev/vmctl/pkg/device/native"
)

//export VMDeviceABI
func VMDeviceABI() C.uint32_t { return 1 }

//export VMDeviceOpen
func VMDeviceOpen(path *C.char, message *C.char, capacity C.uint32_t) C.uint64_t {
	instance, err := native.Open(C.GoString(path), model.New)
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

func instance(handle C.uint64_t) *native.Instance {
	return cgo.Handle(handle).Value().(*native.Instance)
}

//export VMDeviceRead
func VMDeviceRead(handle C.uint64_t, offset C.uint64_t, size C.uint32_t) C.uint64_t {
	return C.uint64_t(instance(handle).Read(uint64(offset), uint32(size)))
}

//export VMDeviceWrite
func VMDeviceWrite(handle C.uint64_t, offset, value C.uint64_t, size C.uint32_t) {
	instance(handle).Write(uint64(offset), uint64(value), uint32(size))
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

func main() {}
