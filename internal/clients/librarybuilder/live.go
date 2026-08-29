// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package librarybuilder

import (
	"context"
	"io"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/subprocess"
)

type Live struct {
	stdout io.Writer
	stderr io.Writer
	runner commandRunner
}

type commandRunner interface {
	Run(context.Context, subprocess.Spec) error
}

type liveRunner struct{}

func (liveRunner) Run(ctx context.Context, spec subprocess.Spec) error {
	return subprocess.Run(ctx, spec)
}

var _ Client = (*Live)(nil)

func NewLive(stdout, stderr io.Writer) *Live {
	return &Live{stdout: stdout, stderr: stderr, runner: liveRunner{}}
}

func (c *Live) Run(ctx context.Context, summary, executable string, arguments ...string) error {
	err := c.commandRunner().Run(ctx, subprocess.Spec{
		Operation: "library builder command", Executable: executable,
		Arguments: arguments, Stdout: c.stdout, Stderr: c.stderr,
	})
	if err == nil {
		return nil
	}
	return &diagnostic.Error{
		Code: diagnostic.CodeUnavailable, Summary: summary,
		Fields: []diagnostic.Field{{Label: "command", Value: executable}}, Cause: err,
	}
}

func (c *Live) commandRunner() commandRunner {
	if c.runner == nil {
		c.runner = liveRunner{}
	}
	return c.runner
}
