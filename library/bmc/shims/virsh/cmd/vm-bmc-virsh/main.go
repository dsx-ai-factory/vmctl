// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/nvidia-dev/vmctl/internal/mediapolicy"
	"github.com/nvidia-dev/vmctl/internal/vsock"
	virsh "github.com/nvidia-dev/vmctl/library/bmc/shims/virsh/internal"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(arguments []string, stdout, stderr io.Writer) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	policy, digest, err := mediapolicy.Load()
	if err != nil {
		if _, writeErr := fmt.Fprintln(stderr, err); writeErr != nil {
			return 1
		}
		return 1
	}
	if len(arguments) == 1 && arguments[0] == "--media-policy" {
		if _, err := fmt.Fprintln(stdout, policy.Summary(digest)); err != nil {
			if _, writeErr := fmt.Fprintln(stderr, "vm-bmc-virsh: standard output cannot be written"); writeErr != nil {
				return 1
			}
			return 1
		}
		return 0
	}
	output, err := (virsh.Client{Dialer: vsock.Dialer{}, MediaPolicy: policy}).Run(ctx, arguments)
	if err != nil {
		if _, writeErr := fmt.Fprintf(stderr, "vm-bmc-virsh: %s\n", err); writeErr != nil {
			return 1
		}
		return 1
	}
	if output == "" {
		return 0
	}
	if _, err := io.WriteString(stdout, output); err != nil {
		if _, writeErr := fmt.Fprintln(stderr, "vm-bmc-virsh: standard output cannot be written"); writeErr != nil {
			return 1
		}
		return 1
	}
	return 0
}
