package cli

import (
	"context"
	"flag"
	"fmt"

	"github.com/awrenn/vm/internal/host"
)

type HostSetupManager interface {
	Dependencies(context.Context, bool, bool) error
	Setup(context.Context, host.SetupOptions) error
}

func (c *CLI) host(args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(c.Stderr, "usage: vm host <deps|setup> [options]")
		return 2
	}
	if c.HostSetup == nil {
		return c.fail(fmt.Errorf("host setup backend is unavailable"))
	}
	switch args[0] {
	case "deps":
		return c.hostDeps(args[1:])
	case "setup":
		return c.hostSetup(args[1:])
	default:
		fmt.Fprintf(c.Stderr, "vm: unknown host command %q\n", args[0])
		return 2
	}
}

func (c *CLI) hostDeps(args []string) int {
	flags := flag.NewFlagSet("host deps", flag.ContinueOnError)
	flags.SetOutput(c.Stderr)
	install := flags.Bool("install", false, "install required runtime packages")
	buildTools := flags.Bool("build-tools", false, "include optional image-build system packages")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if flags.NArg() != 0 {
		fmt.Fprintln(c.Stderr, "usage: vm host deps [--install] [--build-tools]")
		return 2
	}
	if err := c.HostSetup.Dependencies(context.Background(), *install, *buildTools); err != nil {
		return c.fail(err)
	}
	return 0
}

func (c *CLI) hostSetup(args []string) int {
	flags := flag.NewFlagSet("host setup", flag.ContinueOnError)
	flags.SetOutput(c.Stderr)
	apply := flags.Bool("apply", false, "apply the displayed host setup plan")
	development := flags.Bool("development", false, "authorize the current executable path without installing it")
	skipDeps := flags.Bool("skip-deps", false, "skip host dependency installation")
	userID := flags.Int("user-id", 0, "device ACL user ID when not invoked through sudo")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if flags.NArg() != 0 || *userID < 0 {
		fmt.Fprintln(c.Stderr, "usage: vm host setup [--apply] [--development] [--skip-deps] [--user-id UID]")
		return 2
	}
	options := host.SetupOptions{Apply: *apply, Development: *development, SkipDeps: *skipDeps, UserID: *userID}
	if err := c.HostSetup.Setup(context.Background(), options); err != nil {
		return c.fail(err)
	}
	return 0
}
