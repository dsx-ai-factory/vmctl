// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package reconcile

import (
	"context"
	"errors"
	"fmt"
	"time"
)

const defaultStartupDirectoryTimeout = 30 * time.Second

type StateDirectoryRegistry interface {
	Directories() ([]string, error)
}

type StartupRuntime struct {
	Reconcile func(context.Context) error
	Close     func() error
}

type StartupRuntimeFactory func(string) (StartupRuntime, error)

type StartupReport struct {
	Directories int
	Reconciled  int
	Warnings    []error
}

// StartupService reconciles every state directory previously registered with
// the daemon. A failure in one directory is recoverable and cannot prevent the
// daemon from serving unrelated state directories.
type StartupService struct {
	Registry            StateDirectoryRegistry
	Open                StartupRuntimeFactory
	PerDirectoryTimeout time.Duration
}

func (s StartupService) Reconcile(ctx context.Context) (StartupReport, error) {
	if s.Registry == nil {
		return StartupReport{}, errors.New("startup state directory registry is unavailable")
	}
	if s.Open == nil {
		return StartupReport{}, errors.New("startup runtime factory is unavailable")
	}
	directories, err := s.Registry.Directories()
	if err != nil {
		return StartupReport{}, fmt.Errorf("read startup state directory registry: %w", err)
	}
	report := StartupReport{Directories: len(directories)}
	timeout := s.PerDirectoryTimeout
	if timeout <= 0 {
		timeout = defaultStartupDirectoryTimeout
	}
	for _, directory := range directories {
		if err := ctx.Err(); err != nil {
			return report, err
		}
		runtime, openErr := s.Open(directory)
		if openErr != nil {
			report.Warnings = append(report.Warnings, fmt.Errorf("open state directory %s for startup reconciliation: %w", directory, openErr))
			continue
		}
		reconcileCtx, cancel := context.WithTimeout(ctx, timeout)
		reconcileErr := runtime.Reconcile(reconcileCtx)
		cancel()
		closeErr := error(nil)
		if runtime.Close != nil {
			closeErr = runtime.Close()
		}
		if err := errors.Join(reconcileErr, closeErr); err != nil {
			report.Warnings = append(report.Warnings, fmt.Errorf("reconcile state directory %s at daemon startup: %w", directory, err))
			continue
		}
		report.Reconciled++
	}
	return report, nil
}
