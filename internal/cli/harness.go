package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/awrenn/vm/internal/diagnostic"
	"github.com/awrenn/vm/internal/host"
	"github.com/awrenn/vm/internal/projectconfig"
	"github.com/awrenn/vm/internal/state"
	urfavecli "github.com/urfave/cli/v3"
)

func boolOption(name, usage string, aliases ...string) urfavecli.Flag {
	return &urfavecli.BoolFlag{Name: name, Aliases: aliases, Usage: usage}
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
		Usage:        usage,
		ArgsUsage:    argsUsage,
		Flags:        options,
		Action:       commandActionFor(operation),
		OnUsageError: frameworkUsageError,
	}
}

func withAliases(command *urfavecli.Command, aliases ...string) *urfavecli.Command {
	command.Aliases = aliases
	return command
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
	createFlags := []urfavecli.Flag{
		stringOption("name", "", "machine name"),
		stringSliceOption("network", "repeatable flat L2 network name"),
		stringSliceOption("ip", "repeatable [network:]guest address in CIDR notation"),
		stringSliceOption("mac", "repeatable [network:]guest MAC address override"),
		stringOption("image", "", "image tag or ID"),
		stringOption("arch", "", "machine architecture override"),
		intOption("cpus", 0, "virtual CPU override"),
		intOption("memory", 0, "memory override in MiB"),
		boolOption("allow-egress", "add a host-provided egress NIC"),
		fileOption("probes-file", "", "JSON or YAML readiness and health overrides"),
	}
	runFlags := []urfavecli.Flag{
		stringOption("name", "", "machine name"),
		stringSliceOption("network", "repeatable flat L2 network name"),
		stringSliceOption("ip", "repeatable [network:]guest address in CIDR notation"),
		stringSliceOption("mac", "repeatable [network:]guest MAC address override"),
		stringSliceOption("publish", "repeatable HOST_PORT:GUEST_PORT TCP publication"),
		boolOption("allow-egress", "add a host-provided egress NIC"),
		fileOption("probes-file", "", "JSON or YAML readiness and health overrides"),
		boolOption("wait-ready", "wait for guest readiness"),
		durationOption("ready-timeout", 30*time.Minute, "maximum guest readiness wait"),
		boolOption("attach", "attach to the machine console"),
		intOption("cpus", 0, "virtual CPU override"),
		intOption("memory", 0, "memory override in MiB"),
	}

	imageListOptions := []urfavecli.Flag{boolOption("quiet", "print only image IDs", "q")}
	imageListCommand := withAliases(commandLeaf("list", "list images", "", func(ctx context.Context, command *urfavecli.Command) int {
		return c.imagesList(ctx, command.Args().Slice(), command.Bool("quiet"))
	}, imageListOptions...), "ls")
	imageDeleteCommand := withAliases(commandLeaf("delete", "delete images", "<name|hash> [name|hash...]", func(ctx context.Context, command *urfavecli.Command) int {
		return c.imagesDelete(ctx, command.Args().Slice(), command.Bool("force"))
	}, boolOption("force", "destroy dependent machines and their storage", "f")), "rm")
	imageCommand := &urfavecli.Command{
		Name:      "image",
		Aliases:   []string{"images"},
		Usage:     "manage versioned images",
		UsageText: "vm image [--quiet] | vm image <command> [options]",
		Flags:     imageListOptions,
		Action: commandActionFor(func(ctx context.Context, command *urfavecli.Command) int {
			return c.imagesList(ctx, command.Args().Slice(), command.Bool("quiet"))
		}),
		OnUsageError: frameworkUsageError,
		Commands: []*urfavecli.Command{
			imageListCommand,
			imageDeleteCommand,
			commandLeaf("export", "export an image artifact", "<name|hash>", func(ctx context.Context, command *urfavecli.Command) int {
				return c.imageExport(ctx, command.Args().Slice(), command.String("output"))
			}, fileOption("output", "", "artifact output path or '-'")),
			commandLeaf("import", "import an image artifact", "<path|->", func(ctx context.Context, command *urfavecli.Command) int {
				return c.imageImport(ctx, command.Args().Slice(), command.String("tag"), command.Bool("replace"))
			}, stringOption("tag", "", "local image name"), boolOption("replace", "replace the current local tag")),
			commandLeaf("login", "store registry credentials", "<registry>", func(ctx context.Context, command *urfavecli.Command) int {
				return c.imageLogin(ctx, command.Args().Slice(), command.String("username"), command.Bool("password-stdin"))
			}, stringOption("username", "", "registry username"), boolOption("password-stdin", "read the registry secret from standard input")),
			leaf("logout", "remove registry credentials", "<registry>", c.imageLogout),
			commandLeaf("push", "push an image to an OCI registry", "<name|hash> <registry/repository:tag>", func(ctx context.Context, command *urfavecli.Command) int {
				return c.imagePush(ctx, command.Args().Slice(), command.Bool("replace"))
			}, boolOption("replace", "replace an existing remote tag")),
			commandLeaf("pull", "pull an image from an OCI registry", "<registry/repository:tag|@digest>", func(ctx context.Context, command *urfavecli.Command) int {
				return c.imagePull(ctx, command.Args().Slice(), command.String("tag"), command.Bool("replace"))
			}, stringOption("tag", "", "local image name"), boolOption("replace", "replace the current local tag")),
			leaf("prune", "remove unreferenced image versions", "", c.imagesPrune),
		},
	}

	pairCommand := &urfavecli.Command{
		Name:         "pair",
		Usage:        "pair stack networks across hosts",
		Action:       actionFor(c.networkPair),
		OnUsageError: frameworkUsageError,
		Commands: []*urfavecli.Command{
			commandLeaf("offer", "create a pairing offer", "<network>", func(ctx context.Context, command *urfavecli.Command) int {
				return c.networkPairOffer(ctx, command.Args().Slice(), pairOfferOptions{
					advertise: command.String("advertise"), listenPort: command.Int("listen-port"),
					mtu: command.Int("mtu"), quiet: command.Bool("quiet"),
				})
			},
				stringOption("advertise", "", "numeric endpoint advertised to the peer"),
				intOption("listen-port", 51820, "local WireGuard UDP listen port"), intOption("mtu", 0, "WireGuard interface MTU (default: network MTU plus encapsulation overhead)"),
				boolOption("quiet", "print only the offer token", "q")),
			commandLeaf("accept", "accept a pairing offer", "<network> <offer-token>", func(ctx context.Context, command *urfavecli.Command) int {
				return c.networkPairAccept(ctx, command.Args().Slice(), pairAcceptOptions{
					advertise: command.String("advertise"), listenPort: command.Int("listen-port"),
					keepalive: command.Duration("persistent-keepalive"), yes: command.Bool("yes"), quiet: command.Bool("quiet"),
				})
			},
				stringOption("advertise", "", "optional numeric endpoint advertised to the peer"),
				intOption("listen-port", 0, "fixed local WireGuard UDP port"), durationOption("persistent-keepalive", 0, "WireGuard persistent keepalive interval"),
				boolOption("yes", "confirm the displayed fingerprint"), boolOption("quiet", "print only the response token", "q")),
			commandLeaf("complete", "complete a pairing handshake", "<network> <response-token>", func(ctx context.Context, command *urfavecli.Command) int {
				return c.networkPairComplete(ctx, command.Args().Slice(), command.Bool("yes"))
			},
				boolOption("yes", "confirm the displayed fingerprint")),
			leaf("decode", "decode a pairing token", "<token>", c.networkPairDecode),
			commandLeaf("endpoints", "list endpoint candidates", "", func(ctx context.Context, command *urfavecli.Command) int {
				return c.networkPairEndpoints(ctx, command.Args().Slice(), command.Int("port"), command.Bool("json"))
			},
				intOption("port", 51820, "advertised UDP port"), boolOption("json", "print JSON")),
			withAliases(leaf("list", "list network pairs", "", c.networkPairList), "ls"),
			leaf("inspect", "inspect a network pair", "<pair>", c.networkPairInspect),
			leaf("hint", "show how to repair a network pair", "<pair>", c.networkPairHint),
			leaf("reconcile", "reconcile a network pair", "<pair>", c.networkPairReconcile),
			leaf("cancel", "cancel an incomplete network pair", "<pair>", c.networkPairCancel),
			withAliases(leaf("remove", "remove a network pair", "<pair>", c.networkPairRemove), "rm"),
		},
	}

	networkCommand := &urfavecli.Command{
		Name:         "network",
		Usage:        "manage flat L2 networks",
		Action:       actionFor(c.network),
		OnUsageError: frameworkUsageError,
		Commands: []*urfavecli.Command{
			commandLeaf("create", "create a network", "<name>", func(ctx context.Context, command *urfavecli.Command) int {
				return c.networkCreate(ctx, command.Args().Slice(), command.Int("mtu"))
			}, intOption("mtu", 1500, "network MTU")),
			withAliases(leaf("list", "list networks", "", c.networkList), "ls"),
			commandLeaf("inspect", "inspect a network", "<network>", func(ctx context.Context, command *urfavecli.Command) int {
				return c.networkInspect(ctx, command.Args().Slice(), command.String("format"))
			}, stringOption("format", "text", "output format: text or json")),
			commandLeaf("export", "export a network to the host", "<network>", func(ctx context.Context, command *urfavecli.Command) int {
				return c.networkExport(ctx, command.Args().Slice(), command.String("format"))
			}, stringOption("format", "text", "output format: text or json")),
			withAliases(leaf("unexport", "hide a network export", "<network>", c.networkHide), "hide"),
			leaf("reconcile", "reconcile network runtime state", "", c.networkReconcile),
			withAliases(leaf("destroy", "destroy a network", "<network>", c.networkDestroy), "rm"),
			pairCommand,
		},
	}

	stackFile := fileOption("f", "vm.yaml", "stack YAML file")
	stackLeaf := func(name, usage, argsUsage string, options ...urfavecli.Flag) *urfavecli.Command {
		return commandLeaf(name, usage, argsUsage, func(ctx context.Context, command *urfavecli.Command) int {
			args := append([]string{name}, command.Args().Slice()...)
			return c.stack(ctx, args, stackOptions{
				file: command.String("f"), buildImages: command.Bool("build"), forceDown: command.Bool("force"),
				removeOrphans: command.Bool("remove-orphans"),
				checkHealth:   command.Bool("check"), quiet: command.Bool("quiet"), checkTimeout: command.Duration("timeout"),
			})
		}, options...)
	}
	stackCommand := &urfavecli.Command{
		Name:  "stack",
		Usage: "manage a declarative YAML stack",
		Flags: []urfavecli.Flag{stackFile},
		Action: commandActionFor(func(ctx context.Context, command *urfavecli.Command) int {
			return c.stack(ctx, command.Args().Slice(), stackOptions{file: command.String("f"), checkTimeout: 2 * time.Minute})
		}),
		OnUsageError: frameworkUsageError,
		Commands: []*urfavecli.Command{
			stackLeaf("validate", "validate a stack file", ""),
			stackLeaf("config", "print normalized stack configuration", ""),
			stackLeaf("build", "build stack images", "[target...]"),
			stackLeaf("up", "create and start a stack", "", boolOption("build", "rebuild all stack images")),
			withAliases(stackLeaf("ps", "list stack machines", "",
				boolOption("check", "actively check VM health probes"), boolOption("quiet", "print stable name and health fields only", "q"),
				durationOption("timeout", 2*time.Minute, "overall health-check deadline")), "ls"),
			stackLeaf("stop", "stop stack machines", "[machine...]"),
			stackLeaf("down", "destroy a stack", "",
				boolOption("force", "force immediate termination of running VMs"),
				boolOption("remove-orphans", "also destroy stack-owned resources absent from the file")),
		},
	}

	hostCommand := &urfavecli.Command{
		Name:         "host",
		Usage:        "inspect, install, and configure host dependencies",
		Action:       actionFor(c.host),
		OnUsageError: frameworkUsageError,
		Before: func(ctx context.Context, _ *urfavecli.Command) (context.Context, error) {
			if c.HostSetup == nil {
				return ctx, &commandExit{code: 1, cause: &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "host setup is unavailable"}}
			}
			return ctx, nil
		},
		Commands: []*urfavecli.Command{
			commandLeaf("deps", "inspect or install host dependencies", "", func(ctx context.Context, command *urfavecli.Command) int {
				return c.hostDeps(ctx, command.Args().Slice(), command.Bool("install"), command.Bool("build-tools"))
			},
				boolOption("install", "install required runtime packages"), boolOption("build-tools", "include optional image-build system packages")),
			commandLeaf("setup", "configure the host for vm", "", func(ctx context.Context, command *urfavecli.Command) int {
				return c.hostSetup(ctx, command.Args().Slice(), host.SetupOptions{
					Apply: command.Bool("apply"), Development: command.Bool("development"),
					SkipDeps: command.Bool("skip-deps"), UserID: command.Int("user-id"),
				})
			},
				boolOption("apply", "apply the displayed host setup plan"), boolOption("development", "authorize the current executable path without installing it"),
				boolOption("skip-deps", "skip host dependency installation"), intOption("user-id", 0, "device ACL user ID when not invoked through sudo")),
		},
	}

	createCommand := commandLeaf("create", "create a machine definition", "", func(ctx context.Context, command *urfavecli.Command) int {
		return c.create(ctx, command.Args().Slice(), createOptions{
			name: command.String("name"), networks: command.StringSlice("network"), ips: command.StringSlice("ip"),
			macs: command.StringSlice("mac"), image: command.String("image"),
			arch: command.String("arch"), cpus: command.Int("cpus"), memory: command.Int("memory"),
			allowEgress: command.Bool("allow-egress"), probesFile: command.String("probes-file"),
		})
	}, createFlags...)
	listCommand := withAliases(commandLeaf("list", "list machines", "", func(ctx context.Context, command *urfavecli.Command) int {
		return c.list(ctx, command.Args().Slice(), command.Bool("quiet"))
	}, boolOption("quiet", "print only machine IDs", "q")), "ls")
	cloneCommand := commandLeaf("clone", "clone a stopped machine", "<machine>", func(ctx context.Context, command *urfavecli.Command) int {
		return c.clone(ctx, command.Args().Slice(), command.String("name"))
	}, stringOption("name", "", "new machine name"))
	destroyCommand := withAliases(commandLeaf("destroy", "destroy machines", "<machine> [machine...]", func(ctx context.Context, command *urfavecli.Command) int {
		return c.destroy(ctx, command.Args().Slice(), command.Bool("force"))
	}, boolOption("force", "force immediate termination of running machines", "f")), "rm")
	runCommand := commandLeaf("run", "create and start a machine from an image", "<image>", func(ctx context.Context, command *urfavecli.Command) int {
		return c.run(ctx, command.Args().Slice(), runOptions{
			name: command.String("name"), networks: command.StringSlice("network"), ips: command.StringSlice("ip"),
			macs: command.StringSlice("mac"), publications: command.StringSlice("publish"), allowEgress: command.Bool("allow-egress"),
			probesFile: command.String("probes-file"), waitReady: command.Bool("wait-ready"), readyTimeout: command.Duration("ready-timeout"),
			attach: command.Bool("attach"), cpus: command.Int("cpus"), memory: command.Int("memory"),
		})
	}, runFlags...)
	healthCommand := commandLeaf("health", "actively check machine health", "<machine> [machine...]", func(ctx context.Context, command *urfavecli.Command) int {
		return c.health(ctx, command.Args().Slice(), healthOptions{
			wait: command.Bool("wait"), timeout: command.Duration("timeout"), quiet: command.Bool("quiet"),
		})
	}, boolOption("wait", "retry until healthy"), durationOption("timeout", 2*time.Minute, "overall health-check deadline"),
		boolOption("quiet", "print stable name and status fields only", "q"))
	buildCommand := commandLeaf("build", "build and tag an image", "<directory>", func(ctx context.Context, command *urfavecli.Command) int {
		return c.build(ctx, command.Args().Slice(), command.String("t"))
	}, stringOption("t", "", "image tag"))

	root := &urfavecli.Command{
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
			if err := c.initializeState(stateDir); err != nil {
				return ctx, &commandExit{code: 1, cause: err}
			}
			return ctx, nil
		},
		Action: func(_ context.Context, command *urfavecli.Command) error {
			if command.Bool("version") {
				_, _ = fmt.Fprintf(c.Stdout, "vm %s\n", version)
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
		Commands: []*urfavecli.Command{
			createCommand,
			listCommand,
			cloneCommand,
			destroyCommand,
			{
				Name: "publish", Usage: "publish a running machine TCP port", ArgsUsage: "<host-port>:<machine>:<guest-port>",
				Action: actionFor(c.publish), OnUsageError: frameworkUsageError,
				Commands: []*urfavecli.Command{
					withAliases(leaf("list", "list published ports", "[machine]", c.publishList), "ls"),
				},
			},
			leaf("unpublish", "remove a host-loopback TCP publication", "<host-port>[/tcp]", c.unpublish),
			runCommand,
			leaf("start", "start a stopped machine", "<machine>", func(ctx context.Context, args []string) int { return c.lifecycle(ctx, "start", args) }),
			leaf("stop", "stop a running machine", "<machine>", func(ctx context.Context, args []string) int { return c.lifecycle(ctx, "stop", args) }),
			leaf("kill", "force-stop a running or frozen machine", "<machine>", func(ctx context.Context, args []string) int { return c.lifecycle(ctx, "kill", args) }),
			leaf("freeze", "freeze a running machine", "<machine>", func(ctx context.Context, args []string) int { return c.lifecycle(ctx, "freeze", args) }),
			leaf("unfreeze", "resume a frozen machine", "<machine>", func(ctx context.Context, args []string) int { return c.lifecycle(ctx, "unfreeze", args) }),
			{
				Name: "shell", Usage: "open a shell or run a command in a machine", UsageText: "vm shell <machine> [-- <command> [args...]]",
				SkipFlagParsing: true, OnUsageError: frameworkUsageError,
				Action: func(ctx context.Context, command *urfavecli.Command) error {
					if command.Args().Len() == 1 && (command.Args().First() == "--help" || command.Args().First() == "-h") {
						return urfavecli.ShowSubcommandHelp(command)
					}
					return actionFor(c.shell)(ctx, command)
				},
			},
			commandLeaf("logs", "show a machine serial console", "<machine>", func(ctx context.Context, command *urfavecli.Command) int {
				return c.logs(ctx, command.Args().Slice(), command.Bool("follow"))
			}, boolOption("follow", "follow new serial console output", "f")),
			healthCommand,
			leaf("inspect", "show machine diagnostics", "<machine>", c.inspect),
			buildCommand,
			imageCommand,
			networkCommand,
			stackCommand,
			leaf("completion", "generate a shell completion script", "<bash|zsh|fish>", c.completion),
			leaf("doctor", "check host readiness", "", func(ctx context.Context, args []string) int {
				if len(args) != 0 {
					return c.usageFail(unexpectedArguments("vm doctor", args, "vm doctor"))
				}
				return c.doctor(ctx)
			}),
			hostCommand,
			leaf("version", "print the version", "", func(_ context.Context, args []string) int {
				if len(args) != 0 {
					return c.usageFail(unexpectedArguments("vm version", args, "vm version"))
				}
				_, _ = fmt.Fprintf(c.Stdout, "vm %s\n", version)
				return 0
			}),
			{Name: "__complete", Hidden: true, SkipFlagParsing: true, Action: actionFor(c.complete)},
			{Name: "_network-anchor", Hidden: true, SkipFlagParsing: true, Action: actionFor(networkAnchor)},
			{Name: "_vsock-connect", Hidden: true, SkipFlagParsing: true, Action: actionFor(c.vsockConnect)},
			{Name: "_tap-open", Hidden: true, SkipFlagParsing: true, Action: actionFor(c.tapOpen)},
		},
	}

	return root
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
