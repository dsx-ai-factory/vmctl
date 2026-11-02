// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"os"
	"path/filepath"

	toolscp "github.com/nvidia-dev/vmctl/internal/clients/scp"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/internal/identity"
	"github.com/nvidia-dev/vmctl/internal/machinecopy"
	"github.com/nvidia-dev/vmctl/internal/state"
)

func newLiveCopyFactory() CopyFactory {
	return func(store *state.Store, scope Scope) CopyResolvedMachineFiles {
		return func(ctx context.Context, machine domain.Machine, request machinecopy.Request) error {
			sshIdentity, err := identity.EnsureForGuestSSH(ctx, filepath.Join(store.Dir(), "ssh"), store.StrictHostKeyChecking())
			if err != nil {
				return err
			}
			executable, err := os.Executable()
			if err != nil {
				return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "vm executable path could not be determined", Hint: "retry using the repository-built vm executable", Cause: err}
			}
			client := machinecopy.Client{
				VMExecutable: executable, Identity: sshIdentity, SCP: toolscp.NewLive(scope.Stdout, scope.Stderr),
			}
			return client.Copy(ctx, machine, request)
		}
	}
}
