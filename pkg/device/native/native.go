// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package native

import (
	"sync"

	"github.com/nvidia-dev/vmctl/internal/devicecore"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/pkg/device"
)

var registration struct {
	sync.RWMutex
	factory device.Factory
}

// Register installs the model factory during the device main package's init.
// vmctl owns the exported C ABI, handles, launch configuration and shutdown.
func Register(factory device.Factory) error {
	registration.Lock()
	defer registration.Unlock()
	if factory == nil || registration.factory != nil {
		return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "native device must register exactly one model factory"}
	}
	registration.factory = factory
	return nil
}

func open(path string) (*devicecore.Instance, error) {
	registration.RLock()
	factory := registration.factory
	registration.RUnlock()
	if factory == nil {
		return nil, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "native device has no registered model factory"}
	}
	return devicecore.Open(path, factory)
}
