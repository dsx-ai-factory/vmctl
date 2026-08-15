package cli

import (
	"context"
	"flag"
	"io"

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
	switch args[0] {
	case "deps":
		return c.hostDeps(args[1:])
	case "setup":
		return c.hostSetup(args[1:])
	default:
		return c.usageFail(unknownSubcommand("host", args[0], "deps or setup"))
	}
}

func (c *CLI) hostDeps(args []string) int {
	flags := flag.NewFlagSet("host deps", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	install := flags.Bool("install", false, "install required runtime packages")
	buildTools := flags.Bool("build-tools", false, "include optional image-build system packages")
	if err := flags.Parse(args); err != nil {
		return c.usageFail(flagParseError("vm host deps", err))
	}
	if flags.NArg() != 0 {
		return c.usageFail(unexpectedArguments("vm host deps", flags.Args(), "vm host deps [--install] [--build-tools]"))
	}
	if err := c.HostSetup.Dependencies(context.Background(), *install, *buildTools); err != nil {
		return c.fail(err)
	}
	return 0
}

func (c *CLI) hostSetup(args []string) int {
	flags := flag.NewFlagSet("host setup", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	apply := flags.Bool("apply", false, "apply the displayed host setup plan")
	development := flags.Bool("development", false, "authorize the current executable path without installing it")
	skipDeps := flags.Bool("skip-deps", false, "skip host dependency installation")
	userID := flags.Int("user-id", 0, "device ACL user ID when not invoked through sudo")
	if err := flags.Parse(args); err != nil {
		return c.usageFail(flagParseError("vm host setup", err))
	}
	if flags.NArg() != 0 || *userID < 0 {
		return c.usageFail(&diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "host setup options are invalid", Fields: []diagnostic.Field{{Label: "command", Value: "vm host setup"}, {Label: "usage", Value: "vm host setup [--apply] [--development] [--skip-deps] [--user-id UID]"}}})
	}
	options := host.SetupOptions{Apply: *apply, Development: *development, SkipDeps: *skipDeps, UserID: *userID}
	if err := c.HostSetup.Setup(context.Background(), options); err != nil {
		return c.fail(err)
	}
	return 0
}
