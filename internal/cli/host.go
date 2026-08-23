// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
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
	if c.HostSetup == nil {
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "host setup is unavailable"})
	}
	return c.usageFail(unknownSubcommand("host", args[0], "deps or setup"))
}

func (c *CLI) hostDeps(ctx context.Context, args []string, install, buildTools bool) int {
	if len(args) != 0 {
		return c.usageFail(unexpectedArguments("vm host deps", args, "vm host deps [--install] [--build-tools]"))
	}
	if err := c.HostSetup.Dependencies(ctx, install, buildTools); err != nil {
		return c.fail(err)
	}
	return 0
}

func (c *CLI) hostSetup(ctx context.Context, args []string, options host.SetupOptions) int {
	if len(args) != 0 || options.UserID < 0 {
		return c.usageFail(&diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "host setup options are invalid", Fields: []diagnostic.Field{{Label: "command", Value: "vm host setup"}, {Label: "usage", Value: "vm host setup [--apply] [--development] [--skip-deps] [--user-id UID]"}}})
	}
	if err := c.HostSetup.Setup(ctx, options); err != nil {
		return c.fail(err)
	}
	return 0
}

func (c *CLI) doctor(ctx context.Context) int {
	if c.HostReadiness == nil {
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "host readiness inspection is unavailable"})
	}
	report, inspectErr := c.HostReadiness.Inspect(ctx)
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
