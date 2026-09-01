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

	"github.com/nvidia-dev/vmctl/internal/app"
	"github.com/nvidia-dev/vmctl/internal/cli"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/logging"
	"github.com/nvidia-dev/vmctl/internal/vmd"
)

func main() {
	ctx, stop := signal.NotifyContext(context.TODO(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	config, err := vmd.ConfigFromEnvironment(os.LookupEnv)
	if err != nil {
		if writeErr := writeMainDiagnostic(os.Stderr, err); writeErr != nil {
			stop()
			os.Exit(1)
		}
		stop()
		os.Exit(2)
	}
	logOutput := io.Writer(os.Stderr)
	if os.Getenv(vmd.ChildEnvironment) == "1" {
		logOutput, err = logging.WorkerOutput(os.Stderr, os.LookupEnv)
		if err != nil {
			if writeErr := writeMainDiagnostic(os.Stderr, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "vm daemon logging configuration is invalid", Cause: err}); writeErr != nil {
				stop()
				os.Exit(1)
			}
			stop()
			os.Exit(2)
		}
	}
	if err := logging.Configure(logOutput, config.LogLevel); err != nil {
		if writeErr := writeMainDiagnostic(os.Stderr, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "vm daemon logging configuration is invalid", Cause: err}); writeErr != nil {
			stop()
			os.Exit(1)
		}
		stop()
		os.Exit(2)
	}

	profiler, err := startProfilerFromEnvironment(os.Args[1:], os.Stderr)
	if err != nil {
		if writeErr := writeMainDiagnostic(os.Stderr, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "pprof server could not be started", Fields: []diagnostic.Field{{Label: "stage", Value: "open loopback listener"}}, Hint: "unset VM_PPROF_ADDR or choose an available loopback address", Cause: err}); writeErr != nil {
			stop()
			os.Exit(1)
		}
		stop()
		os.Exit(2)
	}

	code := cli.ExitCodeWithRuntimeFactoryAndConfig(ctx, app.NewLiveRuntimeFactory(config), config)
	if profiler != nil {
		if _, err := fmt.Fprintf(os.Stderr, "vm: command completed with exit status %d; blocking to allow pprof connection; send SIGINT or SIGTERM to exit\n", code); err != nil {
			code = 1
		} else {
			select {
			case <-ctx.Done():
			case serveErr := <-profiler.Failures():
				if writeErr := writeMainDiagnostic(os.Stderr, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "pprof server failed", Fields: []diagnostic.Field{{Label: "stage", Value: "serve profiling requests"}}, Hint: "inspect the loopback listener and retry", Cause: serveErr}); writeErr != nil {
					code = 1
				}
				code = 1
			}
		}
		if closeErr := profiler.Close(); closeErr != nil {
			if writeErr := writeMainDiagnostic(os.Stderr, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "pprof server could not be closed", Fields: []diagnostic.Field{{Label: "stage", Value: "close profiling listener"}}, Cause: closeErr}); writeErr != nil {
				code = 1
			}
			code = 1
		}
	}
	stop()
	os.Exit(code)
}

func writeMainDiagnostic(output io.Writer, err error) error {
	_, writeErr := fmt.Fprintf(output, "vm: %s\n", err.Error())
	return writeErr
}
