// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"

	"github.com/awrenn/vm/internal/diagnostic"
	"github.com/awrenn/vm/internal/vmd"
)

type UserDaemonSetupManager interface {
	Install(context.Context) (vmd.SetupResult, error)
	Uninstall(context.Context) (vmd.UninstallResult, error)
}

type UserDaemonServer interface {
	Serve(context.Context) error
}

type commandOnlyDaemonServer interface {
	ServeCommands(context.Context) error
}

func (c *CLI) setupDaemon(ctx context.Context, args []string, uninstall bool) int {
	if len(args) != 0 {
		return c.usageFail(unexpectedArguments("vm setup", args, "vm setup [--uninstall]"))
	}
	if c.DaemonSetup == nil {
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "vm daemon setup is unavailable"})
	}
	if uninstall {
		result, err := c.DaemonSetup.Uninstall(ctx)
		if err != nil {
			return c.fail(err)
		}
		c.printStdoutRaw(result.String())
		return 0
	}
	result, err := c.DaemonSetup.Install(ctx)
	if err != nil {
		return c.fail(err)
	}
	c.printStdoutRaw(result.String())
	return 0
}

func (c *CLI) daemon(ctx context.Context, args []string, commandOnly bool) int {
	if len(args) != 0 {
		return c.usageFail(unexpectedArguments("vm daemon", args, "vm daemon"))
	}
	if c.DaemonServer == nil {
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "vm daemon runtime is unavailable"})
	}
	if commandOnly {
		server, ok := c.DaemonServer.(commandOnlyDaemonServer)
		if !ok {
			return c.fail(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "command-only vm daemon runtime is unavailable"})
		}
		if err := server.ServeCommands(ctx); err != nil {
			return c.fail(err)
		}
		return 0
	}
	if err := c.DaemonServer.Serve(ctx); err != nil {
		return c.fail(err)
	}
	return 0
}
