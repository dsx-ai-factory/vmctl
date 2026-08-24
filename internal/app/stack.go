// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"

	vmstack "github.com/awrenn/vm/internal/stack"
)

type ResolveStackUp func(context.Context, vmstack.Config) (vmstack.UpTargets, error)
type UpStack func(context.Context, vmstack.Config, vmstack.UpTargets, vmstack.UpRequest) (vmstack.Result, error)
type StopStack func(context.Context, vmstack.Config, []string) (vmstack.Result, error)
type DownStack func(context.Context, vmstack.Config, vmstack.DownOptions) (vmstack.Result, error)

type StackService struct {
	ResolveUp ResolveStackUp
	Up        UpStack
	Stop      StopStack
	Down      DownStack
}

type StackServiceConfig struct {
	ResolveUpResolved ResolveStackUp
	UpResolved        UpStack
	StopResolved      StopStack
	DownResolved      DownStack
}

func NewStackService(config StackServiceConfig) StackService {
	return StackService{
		ResolveUp: config.ResolveUpResolved,
		Up:        config.UpResolved,
		Stop:      config.StopResolved,
		Down:      config.DownResolved,
	}
}
