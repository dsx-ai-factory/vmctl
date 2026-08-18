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

func (c *CLI) host(args []string) int {
	if len(args) == 0 {
		return c.usageFail(requiredInput("host command", "vm host", "vm host <deps|setup> [options]"))
	}
	if c.HostSetup == nil {
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "host setup is unavailable"})
	}
	return c.usageFail(unknownSubcommand("host", args[0], "deps or setup"))
}

func (c *CLI) hostDeps(args []string, install, buildTools bool) int {
	if len(args) != 0 {
		return c.usageFail(unexpectedArguments("vm host deps", args, "vm host deps [--install] [--build-tools]"))
	}
	if err := c.HostSetup.Dependencies(context.Background(), install, buildTools); err != nil {
		return c.fail(err)
	}
	return 0
}

func (c *CLI) hostSetup(args []string, options host.SetupOptions) int {
	if len(args) != 0 || options.UserID < 0 {
		return c.usageFail(&diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "host setup options are invalid", Fields: []diagnostic.Field{{Label: "command", Value: "vm host setup"}, {Label: "usage", Value: "vm host setup [--apply] [--development] [--skip-deps] [--user-id UID]"}}})
	}
	if err := c.HostSetup.Setup(context.Background(), options); err != nil {
		return c.fail(err)
	}
	return 0
}
