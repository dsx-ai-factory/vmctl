// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package main

import (
	"context"
	"errors"
	"github.com/nvidia-dev/vmctl/pkg/device/controller"
	"log"
)

func main() {
	if err := controller.Main(context.Background(), "fixture", []string{"host", "chip"}, run); err != nil {
		log.Fatal(err)
	}
}
func run(ctx context.Context, _ string, s controller.Services) (result error) {
	power, err := s.Power("chip")
	if err != nil {
		return err
	}
	for range 2 {
		op, err := power.EnsureOn(ctx, "same-request")
		if err != nil {
			return err
		}
		if err := op.Wait(ctx); err != nil {
			return err
		}
	}
	host, err := s.Observer("host")
	if err != nil {
		return err
	}
	stream, err := host.Observe(ctx)
	if err != nil {
		return err
	}
	defer func() { result = errors.Join(result, stream.Close()) }()
	for {
		if _, err := stream.Next(ctx); err != nil {
			return err
		}
	}
}
