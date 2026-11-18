// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES.
// SPDX-License-Identifier: MIT
package devicecompat

import (
	"github.com/NVIDIA/vmctl/pkg/device"
	"maps"
	"reflect"
)

// SameHardware excludes checkpoint hooks, which change host serialization
// capability without changing guest hardware or device bindings. Package
// identity remains pinned independently when loading captured execution state.
func SameHardware(a, b device.Descriptor) bool {
	a.Ports = maps.Clone(a.Ports)
	b.Ports = maps.Clone(b.Ports)
	for name, p := range a.Ports {
		p.Checkpoint = false
		a.Ports[name] = p
	}
	for name, p := range b.Ports {
		p.Checkpoint = false
		b.Ports[name] = p
	}
	return reflect.DeepEqual(a, b)
}
