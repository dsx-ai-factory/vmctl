// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/nvidia-dev/vmctl/internal/clients/dpuovs"
	nvue "github.com/nvidia-dev/vmctl/library/dpu/shims/nvue/internal"
)

func main() {
	if err := run(); err != nil {
		log.Printf("nico-hardware-shim: %v", err)
		os.Exit(1)
	}
}

func run() error {
	config, err := nvue.ConfigFromEnvironment(os.Getenv)
	if err != nil {
		return err
	}
	logger := log.New(os.Stderr, "nico-hardware-shim: ", log.LstdFlags|log.LUTC)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	return nvue.NewService(config, logger, dpuovs.NewLive()).Run(ctx)
}
