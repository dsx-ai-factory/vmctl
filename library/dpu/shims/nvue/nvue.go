// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package nvue exposes the reusable implementation behind an example-owned
// NVUE hardware-boundary executable.
package nvue

import (
	"log"

	implementation "github.com/nvidia-dev/vmctl/library/dpu/shims/nvue/internal"
)

type Config = implementation.Config
type Dataplane = implementation.Dataplane
type OVSDataplane = implementation.OVSDataplane
type Projection = implementation.Projection
type Runner = implementation.Runner
type Service = implementation.Service

func ConfigFromEnvironment(lookup func(string) string) (Config, error) {
	return implementation.ConfigFromEnvironment(lookup)
}

func NewService(config Config, logger *log.Logger, runner Runner) *Service {
	return implementation.NewService(config, logger, runner)
}
