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
	"github.com/nvidia-dev/vmctl/library/dpu/shims/nvue"
)

func main() {
	config, err := nvue.ConfigFromEnvironment(os.Getenv)
	if err != nil {
		log.Printf("nico-hardware-shim: %v", err)
		os.Exit(1)
	}
	logger := log.New(os.Stderr, "nico-hardware-shim: ", log.LstdFlags|log.LUTC)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if err := nvue.NewService(config, logger, dpuovs.NewLive()).Run(ctx); err != nil {
		logger.Print(err)
		os.Exit(1)
	}
}
