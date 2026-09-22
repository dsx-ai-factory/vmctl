// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/nvidia-dev/vmctl/devices/mlx5/control"
	"github.com/nvidia-dev/vmctl/devices/mlx5/guest"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx, os.Args[1:])
	stop()
	if err != nil {
		if _, writeErr := fmt.Fprintln(os.Stderr, err); writeErr != nil {
			panic(errors.Join(err, writeErr))
		}
		os.Exit(1)
	}
}

func usage(cause error) error {
	return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "Invalid mlx5 backend arguments",
		Hint: "use 'mlx5-dpf agent --bar SERVER_RESOURCE0 --packet-bar SERVER_RESOURCE1' or 'mlx5-dpf query --bar SERVER_RESOURCE0'", Cause: cause}
}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 || (args[0] != "agent" && args[0] != "query") {
		return usage(nil)
	}
	return runAgent(ctx, args)
}

func runAgent(ctx context.Context, args []string) (returnErr error) {
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	resource := flags.String("bar", "", "server configuration BAR")
	packetResource := flags.String("packet-bar", "", "server packet BAR")
	ready := flags.String("ready-file", "", "optional ephemeral readiness marker")
	if err := flags.Parse(args[1:]); err != nil {
		return usage(err)
	}
	if flags.NArg() != 0 || *resource == "" || args[0] == "agent" && *packetResource == "" {
		return usage(nil)
	}
	bar, err := guest.OpenSnapshotBAR(*resource)
	if err != nil {
		return err
	}
	defer func() { returnErr = errors.Join(returnErr, bar.Close()) }()
	if args[0] == "query" {
		c, err := guest.ReadConfiguration(bar)
		if err != nil {
			return err
		}
		if err := json.NewEncoder(os.Stdout).Encode(c); err != nil {
			return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "Cannot write device configuration", Cause: err}
		}
		return nil
	}
	packetBAR, err := guest.OpenPacketBAR(*packetResource)
	if err != nil {
		return err
	}
	defer func() { returnErr = errors.Join(returnErr, packetBAR.Close()) }()
	waiter, err := guest.OpenInterruptWaiter(ctx, *packetResource)
	if err != nil {
		return err
	}
	defer func() { returnErr = errors.Join(returnErr, waiter.Close()) }()
	configuration, err := guest.WaitConfiguration(ctx, bar)
	if err != nil {
		return err
	}
	packets, err := guest.NewConfiguredPacketBackend(packetBAR, configuration, guest.OpenTAP)
	if err != nil {
		return err
	}
	defer func() { returnErr = errors.Join(returnErr, packets.Close()) }()
	network := network{run: runCommand}
	apply := func(ctx context.Context, c control.Configuration) error {
		if err := network.apply(ctx, c); err != nil {
			return err
		}
		if *ready != "" {
			// #nosec G703 -- The root-run service selects its readiness path through an explicit command-line flag.
			if err := os.WriteFile(*ready, nil, 0600); err != nil {
				return failure("Cannot publish mlx5 DPF readiness", err)
			}
		}
		return nil
	}
	if *ready != "" {
		defer func() {
			// #nosec G703 -- Remove the same administrator-selected readiness file created above.
			if err := os.Remove(*ready); err != nil && !errors.Is(err, os.ErrNotExist) {
				returnErr = errors.Join(returnErr, failure("Cannot remove mlx5 DPF readiness", err))
			}
		}()
	}
	agent := guest.Agent{Configuration: bar, Packets: packets, Waiter: waiter, Apply: apply}
	if err := agent.Run(ctx); !errors.Is(err, context.Canceled) {
		return err
	}
	return nil
}
