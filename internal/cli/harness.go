// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/awrenn/vm/internal/diagnostic"
	"github.com/awrenn/vm/internal/projectconfig"
	"github.com/awrenn/vm/internal/state"
	"github.com/awrenn/vm/internal/vmd"
	urfavecli "github.com/urfave/cli/v3"
)

func boolOption(name, usage string, aliases ...string) urfavecli.Flag {
	return &urfavecli.BoolFlag{Name: name, Aliases: aliases, Usage: usage}
}

func completionUsesState(arguments []string) bool {
	for _, argument := range arguments {
		if argument == "__complete" {
			return true
		}
	}
	return false
}

func stringOption(name, value, usage string, aliases ...string) urfavecli.Flag {
	return &urfavecli.StringFlag{Name: name, Aliases: aliases, Usage: usage, Value: value}
}

func fileOption(name, value, usage string, aliases ...string) urfavecli.Flag {
	return &urfavecli.StringFlag{Name: name, Aliases: aliases, Usage: usage, Value: value, TakesFile: true}
}

func intOption(name string, value int, usage string, aliases ...string) urfavecli.Flag {
	return &urfavecli.IntFlag{Name: name, Aliases: aliases, Usage: usage, Value: value}
}

func durationOption(name string, value time.Duration, usage string, aliases ...string) urfavecli.Flag {
	return &urfavecli.DurationFlag{Name: name, Aliases: aliases, Usage: usage, Value: value}
}

func stringSliceOption(name, usage string, aliases ...string) urfavecli.Flag {
	return &urfavecli.StringSliceFlag{Name: name, Aliases: aliases, Usage: usage}
}

type commandExit struct {
	code  int
	cause error
}

type commandNameSinkKey struct{}

func recordCommandName(ctx context.Context, command *urfavecli.Command) {
	if sink, ok := ctx.Value(commandNameSinkKey{}).(func(string)); ok {
		sink(command.FullName())
	}
}

func (exit *commandExit) Error() string {
	if exit.cause == nil {
		return ""
	}
	return exit.cause.Error()
}

func actionFor(operation func(context.Context, []string) int) urfavecli.ActionFunc {
	return func(ctx context.Context, command *urfavecli.Command) error {
		recordCommandName(ctx, command)
		code := operation(ctx, command.Args().Slice())
		if code == 0 {
			return nil
		}
		return &commandExit{code: code}
	}
}

func commandActionFor(operation func(context.Context, *urfavecli.Command) int) urfavecli.ActionFunc {
	return func(ctx context.Context, command *urfavecli.Command) error {
		recordCommandName(ctx, command)
		code := operation(ctx, command)
		if code == 0 {
			return nil
		}
		return &commandExit{code: code}
	}
}

func leaf(name, usage, argsUsage string, operation func(context.Context, []string) int, options ...urfavecli.Flag) *urfavecli.Command {
	return &urfavecli.Command{
		Name:         name,
		Aliases:      commandAliases(name),
		Usage:        usage,
		ArgsUsage:    argsUsage,
		Flags:        options,
		Action:       actionFor(operation),
		OnUsageError: frameworkUsageError,
	}
}

func commandLeaf(name, usage, argsUsage string, operation func(context.Context, *urfavecli.Command) int, options ...urfavecli.Flag) *urfavecli.Command {
	return &urfavecli.Command{
		Name:         name,
		Aliases:      commandAliases(name),
		Usage:        usage,
		ArgsUsage:    argsUsage,
		Flags:        options,
		Action:       commandActionFor(operation),
		OnUsageError: frameworkUsageError,
	}
}

func commandAliases(name string) []string {
	if name == "list" {
		return []string{"ls"}
	}
	return nil
}

func frameworkUsageError(_ context.Context, command *urfavecli.Command, err error, _ bool) error {
	if strings.Contains(err.Error(), "flag needs an argument:") && strings.Contains(err.Error(), "state-dir") {
		return &commandExit{code: 2, cause: &diagnostic.Error{
			Code:    diagnostic.CodeInvalidInput,
			Summary: "state directory path is required",
			Fields: []diagnostic.Field{
				{Label: "option", Value: "--state-dir"},
				{Label: "expected", Value: "a path after '--state-dir'"},
			},
		}}
	}
	if strings.Contains(err.Error(), "state directory path is empty") {
		return &commandExit{code: 2, cause: &diagnostic.Error{
			Code: diagnostic.CodeInvalidInput, Summary: "state directory path is required",
			Fields: []diagnostic.Field{{Label: "option", Value: "--state-dir"}, {Label: "expected", Value: "a non-empty path after '--state-dir='"}},
		}}
	}
	return &commandExit{code: 2, cause: flagParseError(command.FullName(), err)}
}

func (c *CLI) harness() *urfavecli.Command {
	return &urfavecli.Command{
		Name:                      "vm",
		Usage:                     "manages local virtual machines",
		UsageText:                 "vm [--state-dir <path>] <command> [options]",
		Description:               "vm manages local virtual machines.\n\nThe nearest ancestor .vm.cfg supplies project-wide global defaults.",
		HideVersion:               true,
		UseShortOptionHandling:    true,
		DisableSliceFlagSeparator: true,
		Writer:                    c.Stdout,
		ErrWriter:                 c.Stderr,
		Reader:                    c.Stdin,
		Flags: []urfavecli.Flag{
			&urfavecli.StringFlag{
				Name: "state-dir", Usage: "override the persistent state directory", TakesFile: true,
				Validator: func(value string) error {
					if value == "" {
						return errors.New("state directory path is empty")
					}
					return nil
				},
			},
			&urfavecli.BoolFlag{Name: "version", Usage: "print the version", Local: true},
		},
		Before: func(ctx context.Context, command *urfavecli.Command) (context.Context, error) {
			stateDir := command.String("state-dir")
			if command.IsSet("state-dir") && stateDir == "" {
				return ctx, &commandExit{code: 2, cause: &diagnostic.Error{
					Code: diagnostic.CodeInvalidInput, Summary: "state directory path is required",
					Fields: []diagnostic.Field{{Label: "option", Value: "--state-dir"}, {Label: "expected", Value: "a non-empty path after '--state-dir='"}},
				}}
			}
			if c.useRuntimeFactory && usesProcessApplication(c.arguments) {
				if err := c.initializeProcessApplication(ctx); err != nil {
					return ctx, &commandExit{code: 1, cause: err}
				}
				return ctx, nil
			}
			if !vmd.UsesDaemon(c.arguments) && !completionUsesState(c.arguments) {
				return ctx, nil
			}
			if stateDir == "" {
				config, err := projectconfig.Discover("")
				if err != nil {
					return ctx, &commandExit{code: 2, cause: err}
				}
				stateDir = config.StateDir
			}
			if stateDir == "" && c.Store != nil {
				stateDir = c.Store.Dir()
			}
			if stateDir == "" {
				var err error
				stateDir, err = state.DefaultDir()
				if err != nil {
					return ctx, &commandExit{code: 1, cause: err}
				}
			}
			if err := c.initializeState(ctx, stateDir); err != nil {
				return ctx, &commandExit{code: 1, cause: err}
			}
			return ctx, nil
		},
		Action: func(_ context.Context, command *urfavecli.Command) error {
			if command.Bool("version") {
				if code := c.printVersion("text"); code != 0 {
					return &commandExit{code: code}
				}
				return nil
			}
			if command.Args().Present() {
				requested := command.Args().First()
				return &commandExit{code: 2, cause: &diagnostic.Error{
					Code: diagnostic.CodeInvalidInput, Summary: fmt.Sprintf("unknown command %q", requested),
					Fields: []diagnostic.Field{{Label: "requested command", Value: requested}}, Hint: "run 'vm help' to see available commands",
				}}
			}
			return &commandExit{code: 2, cause: &diagnostic.Error{
				Code: diagnostic.CodeInvalidInput, Summary: "command required",
				Fields: []diagnostic.Field{{Label: "usage", Value: "vm [--state-dir <path>] <command> [options]"}},
				Hint:   "run 'vm help' to see available commands",
			}}
		},
		OnUsageError: frameworkUsageError,
		ExitErrHandler: func(context.Context, *urfavecli.Command, error) {
			// CLI.Run renders commandExit exactly once after the harness returns.
		},
		Commands: c.rootCommands(),
	}
}

func usesProcessApplication(arguments []string) bool {
	for _, argument := range arguments {
		if argument == "--help" || argument == "-h" || argument == "--version" {
			return false
		}
	}
	for index := 0; index < len(arguments); index++ {
		argument := arguments[index]
		switch {
		case argument == "--state-dir":
			index++
		case strings.HasPrefix(argument, "--state-dir="):
		case argument == "--version" || argument == "--help" || argument == "-h":
		case strings.HasPrefix(argument, "-"):
		default:
			return argument == "host" || argument == "doctor" || argument == "setup" || argument == "daemon" || argument == "_vsock-connect"
		}
	}
	return false
}

func commandExitCode(err error) int {
	if err == nil {
		return 0
	}
	var exit *commandExit
	if errors.As(err, &exit) {
		return exit.code
	}
	return 1
}
