// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"

	"github.com/awrenn/vm/internal/app"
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

func (c *CLI) daemonApplicationService() app.DaemonService {
	if c.useRuntimeFactory {
		return c.application.Daemon
	}
	var install app.InstallDaemonResolved
	var uninstall app.UninstallDaemonResolved
	if c.DaemonSetup != nil {
		install = c.DaemonSetup.Install
		uninstall = c.DaemonSetup.Uninstall
	}
	var serve app.ServeDaemonResolved
	var serveCommands app.ServeDaemonResolved
	if c.DaemonServer != nil {
		serve = c.DaemonServer.Serve
		if commandServer, ok := c.DaemonServer.(commandOnlyDaemonServer); ok {
			serveCommands = commandServer.ServeCommands
		}
	}
	return app.NewDaemonService(app.DaemonServiceConfig{
		InstallResolved: install, UninstallResolved: uninstall,
		ServeResolved: serve, ServeCommandsResolved: serveCommands,
	})
}

func (c *CLI) setupDaemon(ctx context.Context, args []string, uninstall bool) int {
	if len(args) != 0 {
		return c.usageFail(unexpectedArguments("vm setup", args, "vm setup [--uninstall]"))
	}
	service := c.daemonApplicationService()
	if uninstall {
		if service.Uninstall == nil {
			return c.fail(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "vm daemon setup is unavailable"})
		}
		response, err := service.Uninstall(ctx, app.UninstallDaemonRequest{})
		if err != nil {
			return c.fail(err)
		}
		c.printStdoutRaw(response.Result.String())
		return 0
	}
	if service.Install == nil {
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "vm daemon setup is unavailable"})
	}
	response, err := service.Install(ctx, app.InstallDaemonRequest{})
	if err != nil {
		return c.fail(err)
	}
	c.printStdoutRaw(response.Result.String())
	return 0
}

func (c *CLI) daemon(ctx context.Context, args []string, commandOnly bool) int {
	if len(args) != 0 {
		return c.usageFail(unexpectedArguments("vm daemon", args, "vm daemon"))
	}
	service := c.daemonApplicationService()
	if commandOnly {
		if service.ServeCommands == nil {
			return c.fail(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "command-only vm daemon runtime is unavailable"})
		}
		if _, err := service.ServeCommands(ctx, app.ServeDaemonRequest{}); err != nil {
			return c.fail(err)
		}
		return 0
	}
	if service.Serve == nil {
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "vm daemon runtime is unavailable"})
	}
	if _, err := service.Serve(ctx, app.ServeDaemonRequest{}); err != nil {
		return c.fail(err)
	}
	return 0
}
