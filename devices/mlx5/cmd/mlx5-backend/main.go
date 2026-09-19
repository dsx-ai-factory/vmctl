// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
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
		Hint: "use 'mlx5-backend init --state FILE --mode trusted-host|zero-trust' or 'mlx5-backend serve --state FILE --bar SERVER_RESOURCE0'", Cause: cause}
}

func run(ctx context.Context, args []string) (returnErr error) {
	if len(args) == 0 || (args[0] != "init" && args[0] != "serve") {
		return usage(nil)
	}
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	path := flags.String("state", "", "persistent firmware database")
	mode := flags.String("mode", "", "initial privilege mode (init only)")
	resource := flags.String("bar", "", "server PCI resource0 file (serve only)")
	packetResource := flags.String("packet-bar", "", "server packet BAR resource1 (serve only)")
	if err := flags.Parse(args[1:]); err != nil {
		return usage(err)
	}
	if flags.NArg() != 0 || *path == "" {
		return usage(nil)
	}
	if args[0] == "init" {
		if *resource != "" || *packetResource != "" {
			return usage(nil)
		}
		var selected control.Mode
		switch *mode {
		case "trusted-host":
			selected = control.TrustedHost
		case "zero-trust":
			selected = control.ZeroTrust
		default:
			return usage(nil)
		}
		return control.Initialize(ctx, *path, selected)
	}
	if *resource == "" || *mode != "" {
		return usage(nil)
	}
	store, err := control.Open(ctx, *path)
	if err != nil {
		return err
	}
	defer func() { returnErr = errors.Join(returnErr, store.Close()) }()
	bar, err := guest.OpenBAR(*resource)
	if err != nil {
		return err
	}
	defer func() { returnErr = errors.Join(returnErr, bar.Close()) }()
	backend, err := guest.NewBackend(store, bar)
	if err != nil {
		return err
	}
	runner := backend.Run
	if *packetResource != "" {
		packetBAR, err := guest.OpenBAR(*packetResource)
		if err != nil {
			return err
		}
		defer func() { returnErr = errors.Join(returnErr, packetBAR.Close()) }()
		packets, err := guest.NewPacketBackend(packetBAR, guest.OpenTAP)
		if err != nil {
			return err
		}
		defer func() { returnErr = errors.Join(returnErr, packets.Close()) }()
		runner = func(ctx context.Context) error { return packets.Run(ctx, backend) }
	}
	if err := runner(ctx); err != nil {
		if errors.Is(err, context.Canceled) && ctx.Err() != nil {
			return nil
		}
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "Device backend stopped", Cause: err}
	}
	return nil
}
