// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package app

import (
	"context"

	"github.com/nvidia-dev/vmctl/internal/deviceboot"
	vmmedia "github.com/nvidia-dev/vmctl/internal/media"
	"github.com/nvidia-dev/vmctl/internal/state"
)

type mediaResources struct {
	vmmedia.Service
	device deviceboot.Service
}

func newMediaResources(store *state.Store) mediaResources {
	return mediaResources{Service: vmmedia.NewService(store), device: deviceboot.NewService(store)}
}
func (s mediaResources) Reconcile(ctx context.Context) error {
	if err := s.device.Reconcile(ctx); err != nil {
		return err
	}
	return s.Service.Reconcile(ctx)
}
func (s mediaResources) DestroyOwnedByMachine(ctx context.Context, id string) error {
	if err := s.device.DestroyOwnedByMachine(ctx, id); err != nil {
		return err
	}
	return s.Service.DestroyOwnedByMachine(ctx, id)
}
