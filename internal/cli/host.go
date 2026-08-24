// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"

	"github.com/awrenn/vm/internal/app"
	"github.com/awrenn/vm/internal/diagnostic"
	"github.com/awrenn/vm/internal/host"
)

type HostSetupManager interface {
	Dependencies(context.Context, bool, bool) error
	Setup(context.Context, host.SetupOptions) error
}

type HostReadinessInspector interface {
	Inspect(context.Context) (host.ReadinessReport, error)
}

func (c *CLI) host(_ context.Context, args []string) int {
	if len(args) == 0 {
		return c.usageFail(requiredInput("host command", "vm host", "vm host <deps|setup> [options]"))
	}
	return c.usageFail(unknownSubcommand("host", args[0], "deps or setup"))
}

func (c *CLI) hostApplicationService() app.HostService {
	if c.useRuntimeFactory {
		return c.application.Host
	}
	var dependencies app.RunHostDependencies
	var setup app.RunHostSetup
	if c.HostSetup != nil {
		dependencies = c.HostSetup.Dependencies
		setup = c.HostSetup.Setup
	}
	var inspect app.RunHostInspection
	if c.HostReadiness != nil {
		inspect = c.HostReadiness.Inspect
	}
	return app.NewHostService(app.HostServiceConfig{
		DependenciesResolved: dependencies, SetupResolved: setup, InspectResolved: inspect,
	})
}

func (c *CLI) hostDeps(ctx context.Context, args []string, install, buildTools bool) int {
	if len(args) != 0 {
		return c.usageFail(unexpectedArguments("vm host deps", args, "vm host deps [--install] [--build-tools]"))
	}
	service := c.hostApplicationService()
	if service.Dependencies == nil {
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "host setup is unavailable"})
	}
	if _, err := service.Dependencies(ctx, app.HostDependenciesRequest{Install: install, BuildTools: buildTools}); err != nil {
		return c.fail(err)
	}
	return 0
}

func (c *CLI) hostSetup(ctx context.Context, args []string, options host.SetupOptions) int {
	if len(args) != 0 || options.UserID < 0 {
		return c.usageFail(&diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "host setup options are invalid", Fields: []diagnostic.Field{{Label: "command", Value: "vm host setup"}, {Label: "usage", Value: "vm host setup [--apply] [--development] [--skip-deps] [--user-id UID]"}}})
	}
	service := c.hostApplicationService()
	if service.Setup == nil {
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "host setup is unavailable"})
	}
	if _, err := service.Setup(ctx, app.HostSetupRequest{
		Apply: options.Apply, Development: options.Development,
		SkipDeps: options.SkipDeps, UserID: options.UserID,
	}); err != nil {
		return c.fail(err)
	}
	return 0
}

func (c *CLI) doctor(ctx context.Context) int {
	service := c.hostApplicationService()
	if service.Inspect == nil {
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "host readiness inspection is unavailable"})
	}
	report, inspectErr := service.Inspect(ctx, app.InspectHostRequest{})
	for _, check := range report.Checks {
		status := "ok"
		if !check.OK {
			status = "missing"
		}
		requirement := "optional"
		if check.Required {
			requirement = "required"
		}
		c.printStdoutf("%-10s %-8s %-8s %s\n", check.Name, status, requirement, check.Detail)
	}
	if inspectErr != nil {
		return c.fail(inspectErr)
	}
	return 0
}
