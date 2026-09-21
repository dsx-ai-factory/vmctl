// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"github.com/nvidia-dev/vmctl/devices/power_reset_controller/model"
	"github.com/nvidia-dev/vmctl/pkg/device/controller"
	"log"
)

func main() {
	if err := controller.Main(context.Background(), "power_reset_controller", []string{"host", "chip"}, run); err != nil {
		log.Fatal(err)
	}
}
func run(ctx context.Context, activation string, services controller.Services) error {
	host, err := services.Observer("host")
	if err != nil {
		return err
	}
	chip, err := services.Power("chip")
	if err != nil {
		return err
	}
	return (model.Controller{Host: host, Chip: chip}).Run(ctx, activation)
}
