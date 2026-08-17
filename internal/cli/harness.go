package cli

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/awrenn/vm/internal/diagnostic"
	"github.com/awrenn/vm/internal/projectconfig"
	urfavecli "github.com/urfave/cli/v3"
)

type optionKind uint8

const (
	boolOptionKind optionKind = iota
	stringOptionKind
	intOptionKind
	durationOptionKind
	stringSliceOptionKind
)

type commandOption struct {
	name      string
	aliases   []string
	usage     string
	kind      optionKind
	stringVal string
	intVal    int
	duration  time.Duration
	takesFile bool
}

func boolOption(name, usage string, aliases ...string) commandOption {
	return commandOption{name: name, aliases: aliases, usage: usage, kind: boolOptionKind}
}

func stringOption(name, value, usage string, aliases ...string) commandOption {
	return commandOption{name: name, aliases: aliases, usage: usage, kind: stringOptionKind, stringVal: value}
}

func fileOption(name, value, usage string, aliases ...string) commandOption {
	option := stringOption(name, value, usage, aliases...)
	option.takesFile = true
	return option
}

func intOption(name string, value int, usage string, aliases ...string) commandOption {
	return commandOption{name: name, aliases: aliases, usage: usage, kind: intOptionKind, intVal: value}
}

func durationOption(name string, value time.Duration, usage string, aliases ...string) commandOption {
	return commandOption{name: name, aliases: aliases, usage: usage, kind: durationOptionKind, duration: value}
}

func stringSliceOption(name, usage string, aliases ...string) commandOption {
	return commandOption{name: name, aliases: aliases, usage: usage, kind: stringSliceOptionKind}
}

func (option commandOption) flag() urfavecli.Flag {
	switch option.kind {
	case boolOptionKind:
		return &urfavecli.BoolFlag{Name: option.name, Aliases: option.aliases, Usage: option.usage}
	case stringOptionKind:
		return &urfavecli.StringFlag{Name: option.name, Aliases: option.aliases, Usage: option.usage, Value: option.stringVal, TakesFile: option.takesFile}
	case intOptionKind:
		return &urfavecli.IntFlag{Name: option.name, Aliases: option.aliases, Usage: option.usage, Value: option.intVal}
	case durationOptionKind:
		return &urfavecli.DurationFlag{Name: option.name, Aliases: option.aliases, Usage: option.usage, Value: option.duration}
	case stringSliceOptionKind:
		return &urfavecli.StringSliceFlag{Name: option.name, Aliases: option.aliases, Usage: option.usage}
	default:
		panic("unknown command option kind")
	}
}

// operationArgs is the compatibility seam between the declarative command
// graph and the existing command operations. No raw user options cross this
// boundary: urfave/cli parses and validates them first, then this function
// emits one normalized representation for the operation.
func operationArgs(command *urfavecli.Command, options []commandOption) []string {
	args := make([]string, 0, len(options)+command.Args().Len())
	for _, option := range options {
		if !command.IsSet(option.name) {
			continue
		}
		name := "--" + option.name
		if len(option.name) == 1 {
			name = "-" + option.name
		}
		switch option.kind {
		case boolOptionKind:
			if command.Bool(option.name) {
				args = append(args, name)
			}
		case stringOptionKind:
			args = append(args, name, command.String(option.name))
		case intOptionKind:
			args = append(args, name, strconv.Itoa(command.Int(option.name)))
		case durationOptionKind:
			args = append(args, name, command.Duration(option.name).String())
		case stringSliceOptionKind:
			for _, value := range command.StringSlice(option.name) {
				args = append(args, name, value)
			}
		}
	}
	return append(args, command.Args().Slice()...)
}

type commandExit struct {
	code  int
	cause error
}

func (exit *commandExit) Error() string {
	if exit.cause == nil {
		return ""
	}
	return exit.cause.Error()
}

func actionFor(operation func([]string) int, options ...commandOption) urfavecli.ActionFunc {
	return func(_ context.Context, command *urfavecli.Command) error {
		code := operation(operationArgs(command, options))
		if code == 0 {
			return nil
		}
		return &commandExit{code: code}
	}
}

func prefixedAction(prefix string, operation func([]string) int, options ...commandOption) urfavecli.ActionFunc {
	return func(_ context.Context, command *urfavecli.Command) error {
		args := append([]string{prefix}, operationArgs(command, options)...)
		code := operation(args)
		if code == 0 {
			return nil
		}
		return &commandExit{code: code}
	}
}

func commandFlags(options []commandOption) []urfavecli.Flag {
	flags := make([]urfavecli.Flag, 0, len(options))
	for _, option := range options {
		flags = append(flags, option.flag())
	}
	return flags
}

func leaf(name, usage, argsUsage string, operation func([]string) int, options ...commandOption) *urfavecli.Command {
	return &urfavecli.Command{
		Name:         name,
		Usage:        usage,
		ArgsUsage:    argsUsage,
		Flags:        commandFlags(options),
		Action:       actionFor(operation, options...),
		OnUsageError: frameworkUsageError,
	}
}

func prefixedLeaf(name, usage, argsUsage, prefix string, operation func([]string) int, options ...commandOption) *urfavecli.Command {
	command := leaf(name, usage, argsUsage, operation, options...)
	command.Action = prefixedAction(prefix, operation, options...)
	return command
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
	createOptions := []commandOption{
		stringOption("name", "", "machine name"),
		stringSliceOption("network", "repeatable flat L2 network name"),
		stringSliceOption("ip", "repeatable [network:]guest address in CIDR notation"),
		stringSliceOption("mac", "repeatable [network:]guest MAC address override"),
		stringOption("image", "", "image tag or ID"),
		stringOption("profile", "default", "Go-authored VM profile"),
		stringOption("arch", "", "machine architecture override"),
		intOption("cpus", 0, "virtual CPU override"),
		intOption("memory", 0, "memory override in MiB"),
		boolOption("allow-egress", "add a host-provided egress NIC"),
		fileOption("probes-file", "", "JSON or YAML readiness and health overrides"),
	}
	runOptions := []commandOption{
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
		stringOption("profile", "", "Go-authored VM profile"),
		intOption("cpus", 0, "virtual CPU override"),
		intOption("memory", 0, "memory override in MiB"),
	}

	imageListOptions := []commandOption{boolOption("quiet", "print only image IDs", "q")}
	imageCommand := &urfavecli.Command{
		Name:         "image",
		Aliases:      []string{"images"},
		Usage:        "manage versioned images",
		UsageText:    "vm image [--quiet] | vm image <command> [options]",
		Flags:        commandFlags(imageListOptions),
		Action:       actionFor(c.images, imageListOptions...),
		OnUsageError: frameworkUsageError,
		Commands: []*urfavecli.Command{
			withAliases(leaf("list", "list images", "", c.imagesList, imageListOptions...), "ls"),
			withAliases(leaf("delete", "delete images", "<name|hash> [name|hash...]", c.imagesDelete, boolOption("force", "destroy dependent machines and their storage", "f")), "rm"),
			leaf("export", "export an image artifact", "<name|hash>", c.imageExport, fileOption("output", "", "artifact output path or '-'")),
			leaf("import", "import an image artifact", "<path|->", c.imageImport, stringOption("tag", "", "local image name"), boolOption("replace", "replace the current local tag")),
			leaf("login", "store registry credentials", "<registry>", c.imageLogin, stringOption("username", "", "registry username"), boolOption("password-stdin", "read the registry secret from standard input")),
			leaf("logout", "remove registry credentials", "<registry>", c.imageLogout),
			leaf("push", "push an image to an OCI registry", "<name|hash> <registry/repository:tag>", c.imagePush, boolOption("replace", "replace an existing remote tag")),
			leaf("pull", "pull an image from an OCI registry", "<registry/repository:tag|@digest>", c.imagePull, stringOption("tag", "", "local image name"), boolOption("replace", "replace the current local tag")),
			leaf("prune", "remove unreferenced image versions", "", c.imagesPrune),
		},
	}

	pairCommand := &urfavecli.Command{
		Name:         "pair",
		Usage:        "pair stack networks across hosts",
		Action:       actionFor(c.networkPair),
		OnUsageError: frameworkUsageError,
		Commands: []*urfavecli.Command{
			prefixedLeaf("offer", "create a pairing offer", "", "offer", c.networkPair,
				fileOption("f", "vm.yaml", "stack YAML file"), stringOption("advertise", "", "numeric endpoint advertised to the peer"),
				intOption("listen-port", 51820, "local WireGuard UDP listen port"), intOption("mtu", 1380, "WireGuard interface MTU"),
				boolOption("quiet", "print only the offer token", "q")),
			prefixedLeaf("accept", "accept a pairing offer", "<offer-token>", "accept", c.networkPair,
				fileOption("f", "vm.yaml", "stack YAML file"), stringOption("advertise", "", "optional numeric endpoint advertised to the peer"),
				intOption("listen-port", 0, "fixed local WireGuard UDP port"), durationOption("persistent-keepalive", 0, "WireGuard persistent keepalive interval"),
				boolOption("yes", "confirm the displayed fingerprint"), boolOption("quiet", "print only the response token", "q")),
			prefixedLeaf("complete", "complete a pairing handshake", "<response-token>", "complete", c.networkPair,
				fileOption("f", "vm.yaml", "stack YAML file"), boolOption("yes", "confirm the displayed fingerprint")),
			prefixedLeaf("decode", "decode a pairing token", "<token>", "decode", c.networkPair),
			prefixedLeaf("endpoints", "list endpoint candidates", "", "endpoints", c.networkPair,
				intOption("port", 51820, "advertised UDP port"), boolOption("json", "print JSON")),
			withAliases(prefixedLeaf("list", "list network pairs", "", "list", c.networkPair), "ls"),
			prefixedLeaf("inspect", "inspect a network pair", "<pair>", "inspect", c.networkPair),
			prefixedLeaf("reconcile", "reconcile a network pair", "<pair>", "reconcile", c.networkPair),
			prefixedLeaf("cancel", "cancel an incomplete network pair", "<pair>", "cancel", c.networkPair),
			withAliases(prefixedLeaf("remove", "remove a network pair", "<pair>", "remove", c.networkPair), "rm"),
		},
	}

	networkCommand := &urfavecli.Command{
		Name:         "network",
		Usage:        "manage flat L2 networks",
		Action:       actionFor(c.network),
		OnUsageError: frameworkUsageError,
		Commands: []*urfavecli.Command{
			prefixedLeaf("create", "create a network", "<name>", "create", c.network, intOption("mtu", 1500, "network MTU")),
			withAliases(prefixedLeaf("list", "list networks", "", "list", c.network), "ls"),
			prefixedLeaf("inspect", "inspect a network", "<network>", "inspect", c.network, stringOption("format", "text", "output format: text or json")),
			prefixedLeaf("export", "export a network to the host", "<network>", "export", c.network, stringOption("format", "text", "output format: text or json")),
			withAliases(prefixedLeaf("unexport", "hide a network export", "<network>", "unexport", c.network), "hide"),
			prefixedLeaf("reconcile", "reconcile network runtime state", "", "reconcile", c.network),
			withAliases(prefixedLeaf("destroy", "destroy a network", "<network>", "destroy", c.network), "rm"),
			pairCommand,
		},
	}

	stackFile := fileOption("f", "vm.yaml", "stack YAML file")
	stackLeaf := func(name, usage, argsUsage string, options ...commandOption) *urfavecli.Command {
		allOptions := append([]commandOption{stackFile}, options...)
		command := prefixedLeaf(name, usage, argsUsage, name, c.stack, allOptions...)
		command.Flags = commandFlags(options)
		return command
	}
	stackCommand := &urfavecli.Command{
		Name:         "stack",
		Usage:        "manage a declarative YAML stack",
		Flags:        commandFlags([]commandOption{stackFile}),
		Action:       actionFor(c.stack),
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
			stackLeaf("down", "destroy a stack", "", boolOption("force", "force immediate termination of running VMs")),
		},
	}

	profileCommand := &urfavecli.Command{
		Name:         "profile",
		Usage:        "manage Go-authored VM profiles",
		Action:       actionFor(c.profile),
		OnUsageError: frameworkUsageError,
		Commands: []*urfavecli.Command{
			withAliases(leaf("list", "list profiles", "", c.profileList), "ls"),
			leaf("inspect", "inspect a profile", "<suite/profile>", c.profileInspect),
			leaf("build", "build a profile image", "<suite/profile>", c.profileBuild),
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
			prefixedLeaf("deps", "inspect or install host dependencies", "", "deps", c.host,
				boolOption("install", "install required runtime packages"), boolOption("build-tools", "include optional image-build system packages")),
			prefixedLeaf("setup", "configure the host for vm", "", "setup", c.host,
				boolOption("apply", "apply the displayed host setup plan"), boolOption("development", "authorize the current executable path without installing it"),
				boolOption("skip-deps", "skip host dependency installation"), intOption("user-id", 0, "device ACL user ID when not invoked through sudo")),
		},
	}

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
			if stateDir != "" {
				c.useStateDir(stateDir)
			}
			return ctx, nil
		},
		Action: func(_ context.Context, command *urfavecli.Command) error {
			if command.Bool("version") {
				fmt.Fprintf(c.Stdout, "vm %s\n", version)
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
			leaf("create", "create a machine definition", "", c.create, createOptions...),
			withAliases(leaf("list", "list machines", "", c.list, boolOption("quiet", "print only machine IDs", "q")), "ls"),
			leaf("clone", "clone a stopped machine", "<machine>", c.clone, stringOption("name", "", "new machine name")),
			withAliases(leaf("destroy", "destroy machines", "<machine> [machine...]", c.destroy, boolOption("force", "force immediate termination of running machines", "f")), "rm"),
			{
				Name: "publish", Usage: "publish a running machine TCP port", ArgsUsage: "<host-port>:<machine>:<guest-port>",
				Action: actionFor(c.publish), OnUsageError: frameworkUsageError,
				Commands: []*urfavecli.Command{
					withAliases(leaf("list", "list published ports", "[machine]", c.publishList), "ls"),
				},
			},
			leaf("unpublish", "remove a host-loopback TCP publication", "<host-port>[/tcp]", c.unpublish),
			leaf("run", "create and start a machine from an image", "[image]", c.run, runOptions...),
			leaf("start", "start a stopped machine", "<machine>", func(args []string) int { return c.lifecycle("start", args) }),
			leaf("stop", "stop a running machine", "<machine>", func(args []string) int { return c.lifecycle("stop", args) }),
			leaf("kill", "force-stop a running or frozen machine", "<machine>", func(args []string) int { return c.lifecycle("kill", args) }),
			leaf("freeze", "freeze a running machine", "<machine>", func(args []string) int { return c.lifecycle("freeze", args) }),
			leaf("unfreeze", "resume a frozen machine", "<machine>", func(args []string) int { return c.lifecycle("unfreeze", args) }),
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
			leaf("health", "actively check machine health", "<machine> [machine...]", c.health,
				boolOption("wait", "retry until healthy"), durationOption("timeout", 2*time.Minute, "overall health-check deadline"),
				boolOption("quiet", "print stable name and status fields only", "q")),
			leaf("inspect", "show machine diagnostics", "<machine>", c.inspect),
			leaf("build", "build and tag an image", "<directory>", c.build, stringOption("t", "", "image tag")),
			imageCommand,
			networkCommand,
			profileCommand,
			leaf("profiles", "alias for 'profile list'", "", c.profiles),
			stackCommand,
			leaf("completion", "generate a shell completion script", "<bash|zsh|fish>", c.completion),
			leaf("doctor", "check host readiness", "", func(args []string) int {
				if len(args) != 0 {
					return c.usageFail(unexpectedArguments("vm doctor", args, "vm doctor"))
				}
				return c.doctor()
			}),
			hostCommand,
			leaf("version", "print the version", "", func(args []string) int {
				if len(args) != 0 {
					return c.usageFail(unexpectedArguments("vm version", args, "vm version"))
				}
				fmt.Fprintf(c.Stdout, "vm %s\n", version)
				return 0
			}),
			{Name: "__complete", Hidden: true, SkipFlagParsing: true, Action: actionFor(c.complete)},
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
