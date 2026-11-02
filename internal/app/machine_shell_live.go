// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"io"
	"os"
	"path/filepath"

	toolssh "github.com/nvidia-dev/vmctl/internal/clients/ssh"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/internal/identity"
	"github.com/nvidia-dev/vmctl/internal/shell"
	"github.com/nvidia-dev/vmctl/internal/state"
)

func newLiveShellFactory() ShellFactory {
	return func(store *state.Store) PrepareResolvedMachineShell {
		return func(ctx context.Context, machine domain.Machine, remoteCommand []string) (MachineShellSession, error) {
			sshIdentity, err := identity.EnsureForGuestSSH(ctx, filepath.Join(store.Dir(), "ssh"), store.StrictHostKeyChecking())
			if err != nil {
				return nil, err
			}
			executable, err := os.Executable()
			if err != nil {
				return nil, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "vm executable path could not be determined", Hint: "retry using the repository-built vm executable", Cause: err}
			}
			command := append([]string(nil), remoteCommand...)
			return func(sessionCtx context.Context, stdin io.Reader, stdout, stderr io.Writer) error {
				client := shell.Client{
					VMExecutable: executable,
					Identity:     sshIdentity,
					SSH:          toolssh.NewLive(stdin, stdout, stderr),
				}
				return client.Open(sessionCtx, machine, command)
			}, nil
		}
	}
}
