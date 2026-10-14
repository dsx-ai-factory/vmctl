// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build cgo

// Package testdma exercises the synchronous C borrowing used by native DMA.
package testdma

/*
#include <stdint.h>
static void borrow(void *p) { (void)p; }
*/
import "C"
import "unsafe"

// Borrow subjects a DMA buffer to the same cgo pointer checks as the frontend.
// The C function never retains the pointer.
func Borrow(data []byte) {
	var buffer unsafe.Pointer
	if len(data) != 0 {
		buffer = unsafe.Pointer(&data[0])
	}
	C.borrow(buffer)
}
