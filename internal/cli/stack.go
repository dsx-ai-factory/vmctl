// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/nvidia-dev/vmctl/internal/app"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	vmstack "github.com/nvidia-dev/vmctl/internal/stack"
)

type stackOptions struct {
	file          string
	buildImages   bool
	force         bool
	removeOrphans bool
	checkHealth   bool
	quiet         bool
	checkTimeout  time.Duration
}

func (c *CLI) stack(ctx context.Context, args []string, options stackOptions) int {
	if len(args) == 0 {
		return c.usageFail(&diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "stack command is required", Fields: []diagnostic.Field{{Label: "usage", Value: "vm stack <validate|config|build|up|ps|stop|down> [-f vm.yaml]"}}, Hint: "run 'vm help' to see available commands"})
	}
	command := args[0]
	switch command {
	case "validate", "config", "build", "up", "ps", "stop", "down":
	default:
		return c.usageFail(&diagnostic.Error{
			Code:    diagnostic.CodeInvalidInput,
			Summary: fmt.Sprintf("unknown stack command %q", command),
			Fields: []diagnostic.Field{{
				Label: "expected",
				Value: "validate, config, build, up, ps, stop, or down",
			}},
			Hint: "run 'vm help'",
		})
	}
	positionals := args[1:]
	if command != "build" && command != "stop" && len(positionals) != 0 {
		return c.usageFail(unexpectedArguments("vm stack "+command, positionals, "vm stack "+command+" [-f vm.yaml]"))
	}
	if command == "ps" && options.quiet && !options.checkHealth {
		return c.usageFail(&diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "option requires another option", Fields: []diagnostic.Field{{Label: "command", Value: "vm stack ps"}, {Label: "option", Value: "--quiet"}, {Label: "required option", Value: "--check"}}})
	}
	if command == "ps" && options.checkTimeout <= 0 {
		return c.usageFail(&diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "timeout must be greater than zero", Fields: []diagnostic.Field{{Label: "command", Value: "vm stack ps"}, {Label: "received timeout", Value: options.checkTimeout.String()}}})
	}
	config, err := vmstack.Load(options.file)
	if err != nil {
		return c.fail(err)
	}
	switch command {
	case "validate":
		c.printStdoutf("%s is valid\n", config.Source)
		return 0
	case "config":
		data, err := vmstack.Marshal(config)
		if err != nil {
			return c.fail(err)
		}
		_, err = c.Stdout.Write(data)
		if err != nil {
			return c.fail(err)
		}
		return 0
	case "build":
		return c.stackBuild(ctx, config, positionals)
	case "up":
		return c.stackUp(ctx, config, options.buildImages, options.force)
	case "ps":
		return c.stackPS(ctx, config, options.checkHealth, options.quiet, options.checkTimeout)
	case "stop":
		return c.stackStop(ctx, config, positionals)
	case "down":
		return c.stackDown(ctx, config, options.force, options.removeOrphans)
	}
	return 2
}

func (c *CLI) stackBuild(ctx context.Context, config vmstack.Config, selected []string) int {
	service := c.stackApplicationService()
	if service.Build == nil {
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "stack build capability is unavailable"})
	}
	response, err := service.Build(ctx, app.StackBuildRequest{Config: config, Targets: selected})
	for _, image := range response.Images {
		c.printStdout(image.Hash)
	}
	if err != nil {
		return c.fail(err)
	}
	return 0
}

func (c *CLI) stackUp(ctx context.Context, config vmstack.Config, rebuild, force bool) int {
	service := c.stackApplicationService()
	if service.PrepareUp == nil || service.Up == nil {
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "stack up capability is unavailable"})
	}
	plan, err := service.PrepareUp(ctx, app.StackUpRequest{Config: config, RebuildImages: rebuild, ForceRestart: force})
	for _, image := range plan.BuiltImages {
		c.printStdout(image.Hash)
	}
	if err != nil {
		return c.fail(err)
	}
	response, err := service.Up(ctx, app.ApplyStackUpRequest{Plan: plan})
	var restartRequired *vmstack.GuestRestartRequiredError
	if errors.As(err, &restartRequired) && !force {
		interactive, inspectErr := c.interactive()
		if inspectErr != nil {
			return c.fail(inspectErr)
		}
		if !interactive {
			return c.usageFail(stackRestartConfirmationRequired(config.Name, restartRequired.Machines))
		}
		confirmed, confirmErr := c.confirmStackGuestRestarts(restartRequired.Machines)
		if confirmErr != nil {
			return c.fail(confirmErr)
		}
		if !confirmed {
			return c.fail(&diagnostic.Error{
				Code: diagnostic.CodeConflict, Summary: "stack network reconciliation was cancelled",
				Fields: []diagnostic.Field{{Label: "stack", Value: config.Name}, {Label: "guests requiring restart", Lines: restartRequired.Machines}},
				Hint:   "no stack machine or network state was changed",
			})
		}
		response, err = service.Up(ctx, app.ApplyStackUpRequest{Plan: plan, RestartAuthorized: true})
	}
	if err != nil {
		return c.fail(err)
	}
	for _, id := range response.Result.ResourceIDs {
		c.printStdout(id)
	}
	return 0
}

func stackRestartConfirmationRequired(stackName string, machines []string) error {
	return &diagnostic.Error{
		Code: diagnostic.CodeInvalidInput, Summary: "stack network changes require guest restart confirmation",
		Fields: []diagnostic.Field{{Label: "stack", Value: stackName}, {Label: "guests requiring restart", Lines: machines}},
		Hint:   "rerun with '--force' to force-stop and restart the listed guests non-interactively",
	}
}

func (c *CLI) confirmStackGuestRestarts(machines []string) (bool, error) {
	if err := c.writeStderr("Stack network changes will stop and restart these guests, discarding their in-memory state:\n"); err != nil {
		return false, err
	}
	for _, machine := range machines {
		if err := c.writeStderr("  %s\n", machine); err != nil {
			return false, err
		}
	}
	if err := c.writeStderr("Continue? [y/N]: "); err != nil {
		return false, err
	}
	line, err := bufio.NewReader(c.Stdin).ReadString('\n')
	if err != nil && (!errors.Is(err, io.EOF) || line == "") {
		return false, inputReadError("read stack guest restart confirmation", err)
	}
	answer := strings.ToLower(strings.TrimSpace(line))
	return answer == "y" || answer == "yes", nil
}

func (c *CLI) stackPS(ctx context.Context, config vmstack.Config, checkHealth, quiet bool, timeout time.Duration) int {
	service := c.stackApplicationService()
	if service.List == nil {
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "stack list capability is unavailable"})
	}
	response, err := service.List(ctx, app.StackListRequest{Config: config, CheckHealth: checkHealth, Timeout: timeout})
	if err != nil {
		return c.fail(err)
	}
	if !checkHealth {
		w := tabwriter.NewWriter(c.Stdout, 0, 4, 2, ' ', 0)
		c.printTable(w, "NAME\tSTATE\tIMAGE\tNETWORKS")
		for _, result := range response.Machines {
			machine := result.Machine
			c.printTablef(w, "%s\t%s\t%s\t%s\n", machine.Name, machine.State, machine.Image, machineNetworks(machine))
		}
		if err := w.Flush(); err != nil {
			return c.fail(err)
		}
		return 0
	}
	if quiet {
		for _, result := range response.Machines {
			c.printStdoutf("%s\t%s\n", result.Machine.Name, result.Health)
		}
	} else {
		w := tabwriter.NewWriter(c.Stdout, 0, 4, 2, ' ', 0)
		c.printTable(w, "NAME\tSTATE\tHEALTH\tIMAGE\tNETWORKS\tDETAIL")
		for _, result := range response.Machines {
			machine := result.Machine
			c.printTablef(w, "%s\t%s\t%s\t%s\t%s\t%s\n",
				machine.Name, machine.State, result.Health, machine.Image,
				machineNetworks(machine), oneLine(result.Detail))
		}
		if err := w.Flush(); err != nil {
			return c.fail(err)
		}
	}
	if response.Failed {
		return 1
	}
	return 0
}

func oneLine(value string) string {
	return strings.NewReplacer("\r", " ", "\n", " ", "\t", " ").Replace(value)
}

func (c *CLI) stackStop(ctx context.Context, config vmstack.Config, selected []string) int {
	service := c.stackApplicationService()
	if service.Stop == nil {
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "stack stop capability is unavailable"})
	}
	response, err := service.Stop(ctx, config, selected)
	if err != nil {
		return c.fail(err)
	}
	for _, id := range response.Result.ResourceIDs {
		c.printStdout(id)
	}
	return 0
}

func (c *CLI) stackDown(ctx context.Context, config vmstack.Config, force, removeOrphans bool) int {
	service := c.stackApplicationService()
	if service.Down == nil {
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "stack down capability is unavailable"})
	}
	response, err := service.Down(ctx, config, vmstack.DownOptions{
		Force: force, RemoveOrphans: removeOrphans, Source: config.Source,
	})
	if err != nil {
		return c.fail(err)
	}
	for _, id := range response.Result.ResourceIDs {
		c.printStdout(id)
	}
	c.printStackOrphanWarning(config, response.Result)
	return 0
}

func (c *CLI) printStackOrphanWarning(config vmstack.Config, result vmstack.Result) {
	if len(result.OrphanMachines) == 0 && len(result.OrphanNetworks) == 0 {
		return
	}
	c.printStderr("warning: stack has retained orphan resources")
	c.printStderrf("  stack: %s\n  source: %s\n", config.Name, config.Source)
	if len(result.OrphanMachines) != 0 {
		c.printStderrf("  machines: %s\n", strings.Join(result.OrphanMachines, ", "))
	}
	if len(result.OrphanNetworks) != 0 {
		c.printStderrf("  networks: %s\n", strings.Join(result.OrphanNetworks, ", "))
	}
	c.printStderr("  hint: rerun with '--remove-orphans' to delete them")
}
