// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package vmworker

import (
	"context"
	"os"

	"github.com/nvidia-dev/vmctl/internal/action"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/subprocess"
)

const childEnvironment = "VM_DAEMON_CHILD=1"

type Client interface {
	Output(context.Context, string, string, []string, []string, []*os.File) ([]byte, error)
}

type Live struct{}

func NewLive() *Live { return &Live{} }

func (*Live) Output(ctx context.Context, executable, stateDirectory string, arguments, environment []string, extraFiles []*os.File) ([]byte, error) {
	workerArguments := append([]string{"--state-dir", stateDirectory}, arguments...)
	output, err := action.DoValue(ctx, "execute BMC power worker", func() ([]byte, error) {
		return subprocess.Output(ctx, subprocess.Spec{
			Operation: "execute BMC power worker", Executable: executable,
			Arguments: workerArguments, Environment: append([]string{childEnvironment}, environment...), ExtraFiles: extraFiles,
		})
	})
	if err != nil {
		return nil, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "vm worker process failed", Fields: []diagnostic.Field{{Label: "operation", Value: "BMC power"}}, Cause: err, CauseSensitive: true}
	}
	return output, nil
}
