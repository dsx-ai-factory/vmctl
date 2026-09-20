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

type deviceInstance struct {
	*devicecore.Instance
	memory *dmaAccess
}

func (i *deviceInstance) Close() error {
	i.memory.closed.Store(true)
	return i.Instance.Close()
}

func open(path string) (*deviceInstance, error) { return openDMA(path, nil) }

func openDMA(path string, backend device.Memory) (*deviceInstance, error) {
	registration.RLock()
	factory := registration.factory
	registration.RUnlock()
	if factory == nil {
		return nil, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "native device has no registered model factory"}
	}
	memory := &dmaAccess{backend: backend}
	host := &attachmentHost{memory: memory}
	i, err := devicecore.Open(path, func(port string, peers device.Peers, vmd device.VMD) (device.Model, error) {
		return factory(port, host, peers, vmd)
	})
	if err != nil {
		memory.closed.Store(true)
		return nil, err
	}
	return &deviceInstance{Instance: i, memory: memory}, nil
}
