// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT
package native

// #include <stdint.h>
import "C"
import (
	"slices"
	"unsafe"

	"github.com/NVIDIA/vmctl/pkg/device"
)

// ArmPlatform adds an ACPI companion for BAR0. A firmware handler receives the
// function number and x1–x7 and returns x0–x3 synchronously.
func (s *Setup) ArmPlatform(platform device.ArmPlatform, handler func(uint32, [7]uint64) [4]uint64) error {
	if err := s.mutable(); err != nil {
		return err
	}
	if s.layout.Platform != nil || (len(platform.Functions) != 0) != (handler != nil) {
		return setupError("Arm platform requires one declaration and a handler exactly when firmware functions are declared")
	}
	// An empty list is omitted from the serialized interface descriptor.
	platform.Functions = append([]uint32(nil), platform.Functions...)
	s.layout.Platform = &platform
	s.smc = handler
	return nil
}

//export VMDeviceArmSMC1
func VMDeviceArmSMC1(handle C.uint64_t, id C.uint32_t, args, results *C.uint64_t) C.int {
	i := instance(handle)
	i.callbackMu.Lock()
	defer i.callbackMu.Unlock()
	m, ok := i.Model.(*attachedModel)
	if args == nil || results == nil || !ok || m.smc == nil || m.closed || m.gated || !slices.Contains(m.layout.Platform.Functions, uint32(id)) {
		return -1
	}
	r := m.smc(uint32(id), *(*[7]uint64)(unsafe.Pointer(args)))
	*(*[4]uint64)(unsafe.Pointer(results)) = r
	return 0
}
