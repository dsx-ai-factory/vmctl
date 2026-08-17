package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/awrenn/vm/internal/backend"
	qemubackend "github.com/awrenn/vm/internal/backend/qemu"
	vmbuild "github.com/awrenn/vm/internal/build"
	"github.com/awrenn/vm/internal/diagnostic"
	"github.com/awrenn/vm/internal/disk"
	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/guestenv"
	"github.com/awrenn/vm/internal/host"
	"github.com/awrenn/vm/internal/identifier"
	"github.com/awrenn/vm/internal/lifecycle"
	vmnetwork "github.com/awrenn/vm/internal/network"
	"github.com/awrenn/vm/internal/pairing"
	vmprobe "github.com/awrenn/vm/internal/probe"
	vmprofile "github.com/awrenn/vm/internal/profile"
	"github.com/awrenn/vm/internal/projectconfig"
	"github.com/awrenn/vm/internal/readiness"
	vmreconcile "github.com/awrenn/vm/internal/reconcile"
	vmshell "github.com/awrenn/vm/internal/shell"
	"github.com/awrenn/vm/internal/state"
	"github.com/awrenn/vm/internal/vsock"
)

const version = "0.0.0-dev"

type CLI struct {
	Stdout             io.Writer
	Stderr             io.Writer
	Store              *state.Store
	Backend            backend.VM
	Network            vmnetwork.Manager
	Builder            ImageBuilder
	Disk               disk.Cloner
	Dialer             readiness.Dialer
	Ready              ReadyWaiter
	Probes             ProbeRunner
	ShellRunner        vmshell.Runner
	Stdin              io.Reader
	Profiles           vmprofile.Resolver
	Reconciler         RuntimeReconciler
	PairRuntime        pairing.Runtime
	PairEndpoints      pairing.EndpointDiscoverer
	HostSetup          HostSetupManager
	stackOwner         string
	stackProbeOverride *domain.ProbeOverride
	stackEnv           map[string]string
}

type ImageBuilder interface {
	Build(context.Context, string, map[string]string) (domain.Image, error)
}

type ReadyWaiter interface {
	Wait(context.Context, domain.Machine) error
}

type ProbeRunner interface {
	Check(context.Context, domain.Machine, string) domain.ProbeObservation
	Wait(context.Context, domain.Machine, string) (domain.ProbeObservation, error)
}

type RuntimeReconciler interface {
	Reconcile(context.Context) error
}

type runtimeReconcilerFunc func(context.Context) error

func (fn runtimeReconcilerFunc) Reconcile(ctx context.Context) error { return fn(ctx) }

func New(stdout, stderr io.Writer) *CLI {
	dir, err := state.DefaultDir()
	if err != nil {
		dir = ""
	}
	runtimeDir := filepath.Join(os.TempDir(), fmt.Sprintf("vm-%d", os.Getuid()))
	store := state.New(dir)
	dialer := vsock.Dialer{}
	networkManager := vmnetwork.NewLinuxManager(store, runtimeDir)
	c := &CLI{
		Stdin: os.Stdin, Stdout: stdout, Stderr: stderr, Store: store,
		Backend: qemubackend.New(runtimeDir),
		Network: networkManager,
		Builder: vmbuild.NewPacker(), Disk: disk.NewQEMUImg(),
		Dialer: dialer, ShellRunner: vmshell.ExecRunner{},
		Profiles:      vmprofile.NewResolver(),
		PairEndpoints: pairing.HostEndpointDiscoverer{},
	}
	c.PairRuntime = networkManager
	c.HostSetup = host.NewSetupManager(stdout, stderr)
	c.Probes = vmprobe.Runner{Providers: map[string]vmprobe.Provider{
		"ssh":         vmprobe.SSHProvider{Dialer: dialer, StateDir: store.Dir()},
		"guest-agent": vmprobe.GuestAgentProvider{},
		"http":        vmprobe.HTTPProvider{Dialer: dialer},
		"cloud-init":  vmprobe.CloudInitProvider{},
	}}
	c.Reconciler = runtimeReconcilerFunc(func(ctx context.Context) error {
		reconciler := vmreconcile.New(c.Store, c.Network)
		return reconciler.Reconcile(ctx)
	})
	return c
}

func (c *CLI) Run(args []string) (exitCode int) {
	args, stateDir, err := parseGlobalOptions(args)
	if err != nil {
		return c.usageFail(err)
	}
	if stateDir == "" {
		config, err := projectconfig.Discover("")
		if err != nil {
			return c.usageFail(err)
		}
		stateDir = config.StateDir
	}
	if stateDir != "" {
		c.useStateDir(stateDir)
	}
	defer func() {
		if err := c.Store.Close(); err != nil && exitCode == 0 {
			exitCode = c.fail(err)
		}
	}()
	if len(args) == 0 {
		return c.usageFail(&diagnostic.Error{
			Code:    diagnostic.CodeInvalidInput,
			Summary: "command required",
			Fields:  []diagnostic.Field{{Label: "usage", Value: "vm [--state-dir <path>] <command> [options]"}},
			Hint:    "run 'vm help' to see available commands",
		})
	}
	switch args[0] {
	case "help", "-h", "--help":
		c.printHelp(c.Stdout)
		return 0
	case "version", "--version":
		fmt.Fprintf(c.Stdout, "vm %s\n", version)
		return 0
	case "doctor":
		return c.doctor()
	case "host":
		return c.host(args[1:])
	case "create":
		return c.create(args[1:])
	case "list", "ls":
		return c.list(args[1:])
	case "clone":
		return c.clone(args[1:])
	case "destroy", "rm":
		return c.destroy(args[1:])
	case "publish":
		return c.publish(args[1:])
	case "unpublish":
		return c.unpublish(args[1:])
	case "start", "stop", "kill", "freeze", "unfreeze":
		return c.lifecycle(args[0], args[1:])
	case "network":
		return c.network(args[1:])
	case "build":
		return c.build(args[1:])
	case "image", "images":
		return c.images(args[1:])
	case "run":
		return c.run(args[1:])
	case "completion":
		return c.completion(args[1:])
	case "__complete":
		return c.complete(args[1:])
	case "shell":
		return c.shell(args[1:])
	case "health":
		return c.health(args[1:])
	case "inspect":
		return c.inspect(args[1:])
	case "_vsock-connect":
		return c.vsockConnect(args[1:])
	case "_tap-open":
		return c.tapOpen(args[1:])
	case "profiles":
		return c.profiles(args[1:])
	case "profile":
		return c.profile(args[1:])
	case "stack":
		return c.stack(args[1:])
	default:
		return c.usageFail(&diagnostic.Error{
			Code:    diagnostic.CodeInvalidInput,
			Summary: fmt.Sprintf("unknown command %q", args[0]),
			Fields:  []diagnostic.Field{{Label: "requested command", Value: args[0]}},
			Hint:    "run 'vm help' to see available commands",
		})
	}
}

func parseGlobalOptions(args []string) ([]string, string, error) {
	if len(args) == 0 {
		return args, "", nil
	}
	if args[0] == "--state-dir" {
		if len(args) < 2 || args[1] == "" {
			return nil, "", &diagnostic.Error{
				Code:    diagnostic.CodeInvalidInput,
				Summary: "state directory path is required",
				Fields: []diagnostic.Field{
					{Label: "option", Value: "--state-dir"},
					{Label: "expected", Value: "a path after '--state-dir'"},
				},
			}
		}
		return args[2:], args[1], nil
	}
	if strings.HasPrefix(args[0], "--state-dir=") {
		dir := strings.TrimPrefix(args[0], "--state-dir=")
		if dir == "" {
			return nil, "", &diagnostic.Error{
				Code:    diagnostic.CodeInvalidInput,
				Summary: "state directory path is required",
				Fields: []diagnostic.Field{
					{Label: "option", Value: "--state-dir"},
					{Label: "expected", Value: "a non-empty path after '--state-dir='"},
				},
			}
		}
		return args[1:], dir, nil
	}
	return args, "", nil
}

func (c *CLI) useStateDir(dir string) {
	_ = c.Store.Close()
	store := state.New(dir)
	c.Store = store
	if manager, ok := c.Network.(*vmnetwork.LinuxManager); ok {
		manager.Store = store
	}
	switch runner := c.Probes.(type) {
	case vmprobe.Runner:
		setSSHProbeStateDir(runner, store.Dir())
		c.Probes = runner
	case *vmprobe.Runner:
		setSSHProbeStateDir(*runner, store.Dir())
	}
}

func setSSHProbeStateDir(runner vmprobe.Runner, dir string) {
	provider, ok := runner.Providers["ssh"].(vmprobe.SSHProvider)
	if !ok {
		return
	}
	provider.StateDir = dir
	runner.Providers["ssh"] = provider
}

func (c *CLI) tapOpen(args []string) int {
	if len(args) != 2 {
		return 2
	}
	fd, err := strconv.Atoi(args[1])
	if err != nil || fd < 3 {
		return 2
	}
	if err := vmnetwork.SendTapFile(args[0], fd); err != nil {
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "TAP device cannot be opened", Fields: []diagnostic.Field{{Label: "expected path", Value: "/dev/net/tun"}}, Hint: "run 'vm doctor' to inspect host permissions", Cause: err})
	}
	return 0
}

func (c *CLI) reconcileRuntimeState() error {
	if c.Reconciler == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := c.Reconciler.Reconcile(ctx); err != nil {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "runtime state could not be reconciled", Hint: "inspect machine and network state before retrying", Cause: err}
	}
	return nil
}

func (c *CLI) network(args []string) int {
	if len(args) == 0 {
		return c.usageFail(requiredInput("network command", "vm network", "vm network <create|list|inspect|export|unexport|hide|reconcile|destroy|pair> [options]"))
	}
	switch args[0] {
	case "pair":
		return c.networkPair(args[1:])
	case "export":
		return c.networkExport(args[1:])
	case "unexport", "hide":
		return c.networkHide(args[1:])
	case "inspect":
		return c.networkInspect(args[1:])
	case "reconcile":
		return c.networkReconcile(args[1:])
	case "create":
		flags := flag.NewFlagSet("network create", flag.ContinueOnError)
		flags.SetOutput(io.Discard)
		mtu := flags.Int("mtu", 1500, "network MTU")
		if err := flags.Parse(args[1:]); err != nil {
			return c.usageFail(flagParseError("vm network create", err))
		}
		if flags.NArg() != 1 {
			return c.usageFail(requiredInput("network name", "vm network create", "vm network create [--mtu <576-65535>] <name>"))
		}
		if *mtu < 576 || *mtu > 65535 {
			return c.usageFail(&diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "network MTU is invalid", Fields: []diagnostic.Field{{Label: "received MTU", Value: strconv.Itoa(*mtu)}, {Label: "expected range", Value: "576–65535"}}})
		}
		if err := c.reconcileRuntimeState(); err != nil {
			return c.fail(err)
		}
		id, err := identifier.New()
		if err != nil {
			return c.fail(err)
		}
		network := domain.Network{ID: id, Name: flags.Arg(0), Bridge: linuxInterfaceName("vmb", id), MTU: *mtu, CreatedAt: time.Now().UTC(), Stack: c.stackOwner}
		if err := c.Store.AddNetwork(network); err != nil {
			return c.fail(err)
		}
		fmt.Fprintln(c.Stdout, network.ID)
		return 0
	case "list", "ls":
		if len(args) != 1 {
			return c.usageFail(unexpectedArguments("vm network list", args[1:], "vm network list"))
		}
		if err := c.reconcileRuntimeState(); err != nil {
			return c.fail(err)
		}
		if _, err := c.ensureDefaultNetwork(); err != nil {
			return c.fail(err)
		}
		networks, err := c.Store.ListNetworks()
		if err != nil {
			return c.fail(err)
		}
		w := tabwriter.NewWriter(c.Stdout, 0, 4, 2, ' ', 0)
		exports, err := c.Store.ListNetworkExports()
		if err != nil {
			return c.fail(err)
		}
		exportsByNetwork := make(map[string]domain.NetworkExport, len(exports))
		for _, export := range exports {
			exportsByNetwork[export.NetworkID] = export
		}
		fmt.Fprintln(w, "ID\tNAME\tBRIDGE\tMTU\tEXPORT\tRUNTIME\tHOST IFACE\tMAC")
		for _, network := range networks {
			export, ok := exportsByNetwork[network.ID]
			if !ok {
				fmt.Fprintf(w, "%s\t%s\t%s\t%d\t-\t-\t-\t-\n", shortID(network.ID), network.Name, network.Bridge, network.MTU)
				continue
			}
			observed, observeErr := c.observeExport(network, export)
			if observeErr != nil {
				return c.fail(observeErr)
			}
			fmt.Fprintf(w, "%s\t%s\t%s\t%d\t%s\t%s\t%s\t%s\n", shortID(network.ID), network.Name,
				network.Bridge, network.MTU, export.DesiredState, observed, export.HostInterface, export.HostMAC)
		}
		if err := w.Flush(); err != nil {
			return c.fail(err)
		}
		return 0
	case "destroy", "rm":
		if len(args) != 2 {
			return c.usageFail(requiredInput("network", "vm network destroy", "vm network destroy <network>"))
		}
		if err := c.reconcileRuntimeState(); err != nil {
			return c.fail(err)
		}
		owned, err := c.Store.ResolveNetwork(args[1])
		if err != nil {
			return c.fail(err)
		}
		if owned.Stack != "" {
			return c.fail(stackOwnedError("network", owned.Name, owned.Stack))
		}
		network, err := c.Store.RemoveNetwork(args[1])
		if err != nil {
			return c.fail(err)
		}
		if c.Network != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			if err := c.Network.Destroy(ctx, network); err != nil {
				if rollbackErr := c.Store.AddNetwork(network); rollbackErr != nil {
					return c.fail(&diagnostic.Error{Code: diagnostic.CodeInternal, Summary: "network runtime cleanup failed and its saved state could not be restored", Fields: []diagnostic.Field{{Label: "network", Value: network.Name}, {Label: "possible saved state", Value: "deleted"}, {Label: "possible runtime state", Value: "present"}}, Hint: "inspect the state database and network namespace before retrying", Cause: err, Related: []error{rollbackErr}})
				}
				return c.fail(err)
			}
		}
		fmt.Fprintln(c.Stdout, network.ID)
		return 0
	default:
		return c.usageFail(unknownSubcommand("network", args[0], "create, list, inspect, export, unexport, hide, reconcile, destroy, or pair"))
	}
}

func (c *CLI) ensureDefaultNetwork() (domain.Network, error) {
	id, err := identifier.New()
	if err != nil {
		return domain.Network{}, err
	}
	network := domain.Network{ID: id, Name: "default", Bridge: linuxInterfaceName("vmb", id), MTU: 1500, CreatedAt: time.Now().UTC()}
	return c.Store.EnsureDefaultNetwork(network)
}

func linuxInterfaceName(prefix, id string) string {
	compact := strings.ReplaceAll(id, "-", "")
	remaining := 15 - len(prefix)
	if len(compact) > remaining {
		compact = compact[:remaining]
	}
	return prefix + compact
}

func (c *CLI) list(args []string) int {
	flags := flag.NewFlagSet("list", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	quiet := false
	flags.BoolVar(&quiet, "q", false, "print only machine IDs")
	flags.BoolVar(&quiet, "quiet", false, "print only machine IDs")
	if err := flags.Parse(args); err != nil {
		return c.usageFail(flagParseError("vm list", err))
	}
	if flags.NArg() != 0 {
		return c.usageFail(unexpectedArguments("vm list", flags.Args(), "vm list [-q]"))
	}
	if err := c.reconcileRuntimeState(); err != nil {
		return c.fail(err)
	}
	machines, err := c.Store.List()
	if err != nil {
		return c.fail(err)
	}
	if quiet {
		for _, machine := range machines {
			fmt.Fprintln(c.Stdout, machine.ID)
		}
		return 0
	}
	w := tabwriter.NewWriter(c.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "ID\tNAME\tSTATE\tHEALTH\tIMAGE\tCPUS\tMEMORY\tNETWORKS\tIPS")
	for _, machine := range machines {
		health := "unknown"
		if machine.HealthObservation != nil {
			health = fmt.Sprintf("%s (%s ago)", machine.HealthObservation.Status, time.Since(machine.HealthObservation.ObservedAt).Round(time.Second))
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%d\t%dMiB\t%s\t%s\n",
			shortID(machine.ID), machine.Name, machine.State, health, valueOrDash(machine.Image),
			machine.CPUs, machine.MemoryMiB, machineNetworks(machine), machineIPs(machine))
	}
	if err := w.Flush(); err != nil {
		return c.fail(err)
	}
	return 0
}

func machineNetworks(machine domain.Machine) string {
	values := make([]string, 0, len(machine.NICs))
	for _, nic := range machine.NICs {
		values = append(values, nic.NetworkName)
	}
	return valueOrDash(strings.Join(values, ","))
}

func machineIPs(machine domain.Machine) string {
	values := make([]string, 0, len(machine.NICs))
	for _, nic := range machine.NICs {
		if nic.IP != "" {
			values = append(values, nic.NetworkName+":"+nic.IP)
		}
	}
	return valueOrDash(strings.Join(values, ","))
}

func (c *CLI) clone(args []string) int {
	flags := flag.NewFlagSet("clone", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	name := flags.String("name", "", "new machine name")
	if len(args) == 3 && !strings.HasPrefix(args[0], "-") && args[1] == "--name" {
		args = []string{args[1], args[2], args[0]}
	}
	if err := flags.Parse(args); err != nil {
		return c.usageFail(flagParseError("vm clone", err))
	}
	if flags.NArg() != 1 || *name == "" {
		return c.usageFail(&diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "clone source and name are required", Fields: []diagnostic.Field{{Label: "command", Value: "vm clone"}, {Label: "usage", Value: "vm clone <machine> --name <new-name>"}}})
	}
	if err := c.reconcileRuntimeState(); err != nil {
		return c.fail(err)
	}
	id, err := identifier.New()
	if err != nil {
		return c.fail(err)
	}
	source, err := c.Store.Resolve(flags.Arg(0))
	if err != nil {
		return c.fail(err)
	}
	if source.State != domain.MachineStopped {
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "machine cannot be cloned", Fields: []diagnostic.Field{{Label: "machine", Value: source.Name}, {Label: "current state", Value: string(source.State)}, {Label: "required state", Value: "stopped"}}, Hint: fmt.Sprintf("run 'vm stop %s' first", source.Name), Cause: state.ErrMachineRunning})
	}
	machineDir := filepath.Join(c.Store.Dir(), "machines", id)
	var diskPath string
	if source.DiskPath != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		defer cancel()
		diskPath, err = c.Disk.Copy(ctx, source.DiskPath, machineDir)
		if err != nil {
			return c.fail(err)
		}
	}
	configDrivePath, err := guestenv.CreateConfigDrive(machineDir, id, source.Env)
	if err != nil {
		_ = os.RemoveAll(machineDir)
		return c.fail(err)
	}
	clone, err := c.Store.Clone(flags.Arg(0), domain.Machine{
		ID: id, Name: *name, VsockCID: vsock.CIDForID(id),
		DiskPath: diskPath, ConfigDrivePath: configDrivePath, CreatedAt: time.Now().UTC(),
	})
	if err != nil {
		if diskPath != "" || configDrivePath != "" {
			_ = os.RemoveAll(machineDir)
		}
		return c.fail(err)
	}
	fmt.Fprintln(c.Stdout, clone.ID)
	return 0
}

func (c *CLI) destroy(args []string) int {
	flags := flag.NewFlagSet("destroy", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	force := flags.Bool("f", false, "force immediate termination of running machines")
	flags.BoolVar(force, "force", false, "force immediate termination of running machines")
	if err := flags.Parse(args); err != nil {
		return c.usageFail(flagParseError("vm destroy", err))
	}
	if flags.NArg() == 0 {
		return c.usageFail(requiredInput("machine", "vm destroy", "vm destroy [-f] <machine> [machine...]"))
	}
	if err := c.reconcileRuntimeState(); err != nil {
		return c.fail(err)
	}
	service := lifecycle.Service{Store: c.Store, Backend: c.Backend, Network: c.Network}
	for _, target := range flags.Args() {
		owned, err := c.Store.Resolve(target)
		if err != nil {
			return c.fail(err)
		}
		if owned.Stack != "" {
			return c.fail(stackOwnedError("machine", owned.Name, owned.Stack))
		}
		if *force {
			machine := owned
			if err := c.clearPublications(machine); err != nil {
				return c.fail(err)
			}
			machine.Publications = nil
			if machine.State == domain.MachineRunning || machine.State == domain.MachineFrozen {
				ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
				_, err = service.Kill(ctx, machine.ID)
				cancel()
				if err != nil {
					return c.fail(err)
				}
			}
		}
		machine, err := c.Store.Remove(target)
		if err != nil {
			return c.fail(err)
		}
		machineDir := filepath.Join(c.Store.Dir(), "machines", machine.ID)
		if err := os.RemoveAll(machineDir); err != nil {
			return c.fail(deletedMachineStorageError(machine, machineDir, err))
		}
		fmt.Fprintln(c.Stdout, machine.ID)
	}
	return 0
}

func stackOwnedError(resource, name, stack string) error {
	return &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: resource + " is managed by a stack", Fields: []diagnostic.Field{{Label: resource, Value: name}, {Label: "stack", Value: stack}}, Hint: "use 'vm stack down -f <path>' with the owning stack file"}
}

func (c *CLI) destroyImageMachines(machines []identifier.Candidate) error {
	service := lifecycle.Service{Store: c.Store, Backend: c.Backend, Network: c.Network}
	for _, candidate := range machines {
		machine, err := c.Store.Resolve(candidate.ID)
		if err != nil {
			return err
		}
		if err := c.clearPublications(machine); err != nil {
			return err
		}
		if len(machine.Publications) != 0 {
			if _, err := c.Store.Update(machine.ID, func(current *domain.Machine) error {
				current.Publications = nil
				return nil
			}); err != nil {
				return err
			}
		}
		if machine.State == domain.MachineRunning || machine.State == domain.MachineFrozen {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			_, err = service.Kill(ctx, machine.ID)
			cancel()
			if err != nil {
				return err
			}
		}
		if _, err := c.Store.Remove(machine.ID); err != nil {
			return err
		}
		machineDir := filepath.Join(c.Store.Dir(), "machines", machine.ID)
		if err := os.RemoveAll(machineDir); err != nil {
			return deletedMachineStorageError(machine, machineDir, err)
		}
	}
	return nil
}

func deletedMachineStorageError(machine domain.Machine, path string, cause error) error {
	return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "machine was deleted but its storage could not be removed", Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "orphaned path", Value: path}}, Hint: "inspect and remove the orphaned directory manually", Cause: cause}
}

func (c *CLI) fail(err error) int {
	c.printError(err)
	return 1
}

func (c *CLI) usageFail(err error) int {
	c.printError(err)
	return 2
}

func requiredInput(resource, command, usage string) error {
	return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: resource + " is required", Fields: []diagnostic.Field{{Label: "command", Value: command}, {Label: "usage", Value: usage}}}
}

func unexpectedArguments(command string, args []string, usage string) error {
	return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "command does not accept these arguments", Fields: []diagnostic.Field{{Label: "command", Value: command}, {Label: "unexpected arguments", Value: strings.Join(args, " ")}, {Label: "usage", Value: usage}}}
}

func unknownSubcommand(resource, received, accepted string) error {
	return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: fmt.Sprintf("unknown %s command %q", resource, received), Fields: []diagnostic.Field{{Label: "requested command", Value: received}, {Label: "expected", Value: accepted}}, Hint: "run 'vm help' to see available commands"}
}

func flagParseError(command string, err error) error {
	message := err.Error()
	if option, found := strings.CutPrefix(message, "flag provided but not defined: -"); found {
		return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "option is not supported", Fields: []diagnostic.Field{{Label: "command", Value: command}, {Label: "received option", Value: "--" + strings.TrimSpace(option)}}, Hint: "run 'vm help' for command usage", Cause: err}
	}
	if option, found := strings.CutPrefix(message, "flag needs an argument: -"); found {
		return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "option value is required", Fields: []diagnostic.Field{{Label: "command", Value: command}, {Label: "option", Value: "--" + strings.TrimSpace(option)}}, Hint: "run 'vm help' for command usage", Cause: err}
	}
	if strings.HasPrefix(message, "invalid value ") {
		option := ""
		received := ""
		if quoted := strings.TrimPrefix(message, "invalid value "); strings.HasPrefix(quoted, "\"") {
			if end := strings.Index(quoted[1:], "\""); end >= 0 {
				received = quoted[1 : end+1]
			}
		}
		if marker := strings.Index(message, " for flag -"); marker >= 0 {
			remainder := message[marker+len(" for flag -"):]
			option, _, _ = strings.Cut(remainder, ":")
		}
		fields := []diagnostic.Field{{Label: "command", Value: command}}
		if option != "" {
			fields = append(fields, diagnostic.Field{Label: "option", Value: "--" + option})
		}
		if received != "" {
			fields = append(fields, diagnostic.Field{Label: "received value", Value: received})
		}
		if strings.Contains(option, "timeout") || option == "persistent-keepalive" {
			fields = append(fields, diagnostic.Field{Label: "expected", Value: "a duration such as '30s' or '2m'"})
		}
		return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "option value is invalid", Fields: fields, Hint: "run 'vm help' for command usage", Cause: err}
	}
	return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "command options are invalid", Fields: []diagnostic.Field{{Label: "command", Value: command}}, Hint: "run 'vm help' for command usage", Cause: err}
}

func machineResourcesError(machine domain.Machine) error {
	return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "machine resources are invalid", Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "resolved CPUs", Value: strconv.Itoa(machine.CPUs)}, {Label: "resolved memory", Value: fmt.Sprintf("%d MiB", machine.MemoryMiB)}, {Label: "expected", Value: "CPUs and memory greater than zero"}}}
}

func (c *CLI) printError(err error) {
	var structured *diagnostic.Error
	if errors.As(err, &structured) {
		fmt.Fprintf(c.Stderr, "vm: %s\n", structured.Error())
		return
	}
	structured = &diagnostic.Error{Code: diagnostic.CodeInternal, Summary: "operation failed", Cause: err}
	fmt.Fprintf(c.Stderr, "vm: %s\n", structured.Error())
}

func shortID(id string) string {
	if len(id) <= 12 {
		return id
	}
	return id[:12]
}

func shortHash(hash string) string {
	hash = strings.TrimPrefix(hash, "sha256:")
	return shortID(hash)
}

func valueOrDash(value string) string {
	if strings.TrimSpace(value) == "" {
		return "-"
	}
	return value
}

func (c *CLI) doctor() int {
	checks := host.NewInspector().Checks()
	for _, check := range checks {
		status := "ok"
		if !check.OK {
			status = "missing"
		}
		requirement := "optional"
		if check.Required {
			requirement = "required"
		}
		fmt.Fprintf(c.Stdout, "%-10s %-8s %-8s %s\n", check.Name, status, requirement, check.Detail)
	}
	if !host.Ready(checks) {
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "host is not ready", Fields: []diagnostic.Field{{Label: "required components", Value: "one or more checks shown above are missing"}}, Hint: "install the required components and run 'vm doctor' again"})
	}
	return 0
}

func (c *CLI) printHelp(w io.Writer) {
	fmt.Fprint(w, `vm manages local virtual machines

Usage:
  vm [--state-dir <path>] <command> [options]

Global options:
  --state-dir <path>  Override the persistent state directory

Project config:
  The nearest ancestor .vm.cfg supplies project-wide global defaults.

Machine commands:
  create     Create a machine definition
  list       List machines
  clone      Clone a machine definition
  destroy    Destroy a machine
  publish    Publish a running machine's TCP port on host loopback
  unpublish  Remove a host-loopback TCP publication
  run        Create and start a machine from an image
  start      Start a stopped machine
  stop       Stop a running machine
  kill       Force-stop a running or frozen machine
  freeze     Freeze a running machine
  unfreeze   Resume a frozen machine
  shell      Open a shell or run a command in a machine
  health     Actively check machine health
  inspect    Show probe configuration and machine diagnostics

Image and network commands:
  build      Build and tag an image
  image      List, transfer, publish, delete, and prune versioned images (images is an alias)
  network    Manage flat L2 networks
  profile    List, inspect, and build Go-authored VM profiles
  profiles   Alias for 'profile list'

Stack commands:
  stack      Validate and manage a declarative YAML stack

Other commands:
  completion Generate shell completion
  doctor     Check host readiness
  host       Inspect, install, and configure host dependencies
  version    Print the version
  help       Show this help
`)
}

func Main() {
	os.Exit(ExitCode())
}

func ExitCode() int { return New(os.Stdout, os.Stderr).Run(os.Args[1:]) }
