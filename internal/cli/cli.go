// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/awrenn/vm/internal/app"
	"github.com/awrenn/vm/internal/backend"
	qemubackend "github.com/awrenn/vm/internal/backend/qemu"
	vmbuild "github.com/awrenn/vm/internal/build"
	"github.com/awrenn/vm/internal/buildinfo"
	toolip "github.com/awrenn/vm/internal/clients/ip"
	toolqemuimg "github.com/awrenn/vm/internal/clients/qemuimg"
	toolssh "github.com/awrenn/vm/internal/clients/ssh"
	toolsystemd "github.com/awrenn/vm/internal/clients/systemd"
	"github.com/awrenn/vm/internal/diagnostic"
	"github.com/awrenn/vm/internal/disk"
	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/identifier"
	vmimage "github.com/awrenn/vm/internal/image"
	vmnetwork "github.com/awrenn/vm/internal/network"
	"github.com/awrenn/vm/internal/pairing"
	vmprobe "github.com/awrenn/vm/internal/probe"
	"github.com/awrenn/vm/internal/projectconfig"
	"github.com/awrenn/vm/internal/readiness"
	vmreconcile "github.com/awrenn/vm/internal/reconcile"
	"github.com/awrenn/vm/internal/state"
	"github.com/awrenn/vm/internal/vmd"
	"github.com/awrenn/vm/internal/vsock"
)

type CLI struct {
	Stdout            io.Writer
	Stderr            io.Writer
	stdout            *trackedWriter
	stderr            *trackedWriter
	command           string
	arguments         []string
	Store             *state.Store
	Backend           backend.VM
	Console           backend.ConsoleOpener
	Network           vmnetwork.Manager
	NetworkExports    vmnetwork.ExportManager
	Builder           vmimage.Builder
	Disk              disk.Cloner
	Dialer            readiness.Dialer
	Ready             ReadyWaiter
	Probes            ProbeRunner
	ShellSSH          toolssh.Client
	Stdin             io.Reader
	Reconciler        RuntimeReconciler
	PairRuntime       pairing.Runtime
	PairEndpoints     pairing.EndpointDiscoverer
	PairEndpointCheck pairing.EndpointAvailabilityChecker
	HostSetup         HostSetupManager
	HostReadiness     HostReadinessInspector
	DaemonSetup       UserDaemonSetupManager
	DaemonServer      UserDaemonServer
	HostArchitecture  string
	BuildInfo         buildinfo.Info
	networkRuntimes   *vmnetwork.RuntimeServices
	RuntimeFactory    app.RuntimeFactory
	application       app.Runtime
	applicationDir    string
	applicationOpen   bool
	useRuntimeFactory bool
}

type ReadyWaiter interface {
	Wait(context.Context, domain.Machine) error
}

type ProbeRunner interface {
	Check(context.Context, domain.Machine, string) (domain.ProbeObservation, error)
	Wait(context.Context, domain.Machine, string) (domain.ProbeObservation, error)
}

type RuntimeReconciler interface {
	Reconcile(context.Context) error
}

type runtimeReconcilerFunc func(context.Context) error

func (fn runtimeReconcilerFunc) Reconcile(ctx context.Context) error { return fn(ctx) }

type deferredNetworkManager struct{}

var defaultNetworkManager vmnetwork.Manager = deferredNetworkManager{}

func (deferredNetworkManager) Prepare(context.Context, domain.Machine) (domain.NetworkAttachment, error) {
	return domain.NetworkAttachment{}, errors.New("network manager used before state initialization")
}

func (deferredNetworkManager) Release(context.Context, domain.NetworkAttachment) error {
	return errors.New("network manager used before state initialization")
}

func (deferredNetworkManager) Destroy(context.Context, domain.Network) error {
	return errors.New("network manager used before state initialization")
}

func New(stdout, stderr io.Writer) *CLI {
	runtimeDir := defaultQEMURuntimeDir()
	dialer := vsock.Dialer{}
	qemuBackend := qemubackend.New(runtimeDir)
	trackedStdout := newTrackedWriter(stdout)
	trackedStderr := newTrackedWriter(stderr)
	c := &CLI{
		Stdin: os.Stdin, Stdout: trackedStdout, Stderr: trackedStderr,
		stdout: trackedStdout, stderr: trackedStderr,
		HostArchitecture: runtime.GOARCH,
		BuildInfo:        buildinfo.Current(),
		Backend:          qemuBackend, Console: qemuBackend,
		Network: defaultNetworkManager,
		Builder: vmbuild.NewPacker(), Disk: disk.NewCloner(toolqemuimg.NewLive()),
		Dialer: dialer, ShellSSH: toolssh.NewLive(os.Stdin, trackedStdout, trackedStderr),
		PairEndpoints:     pairing.HostEndpointDiscoverer{},
		PairEndpointCheck: pairing.HostEndpointAvailabilityChecker{},
	}
	c.DaemonSetup = vmd.NewSetupManager(toolsystemd.NewLive())
	c.DaemonServer = vmd.NewServer(trackedStderr)
	c.Reconciler = runtimeReconcilerFunc(func(ctx context.Context) error {
		var observers []vmreconcile.RuntimeObserver
		if observer, ok := c.Backend.(vmreconcile.RuntimeObserver); ok {
			observers = append(observers, observer)
		}
		reconciler := vmreconcile.New(c.Store, c.Network, observers...)
		return reconciler.Reconcile(ctx)
	})
	return c
}

// NewWithRuntimeFactory constructs a CLI that opens application services
// through the supplied typed factory. A nil factory intentionally leaves
// stateful application capabilities unavailable.
func NewWithRuntimeFactory(stdout, stderr io.Writer, factory app.RuntimeFactory) *CLI {
	c := New(stdout, stderr)
	c.RuntimeFactory = factory
	c.useRuntimeFactory = true
	return c
}

func defaultQEMURuntimeDir() string {
	base := os.Getenv("XDG_RUNTIME_DIR")
	if base == "" {
		return ""
	}
	return filepath.Join(base, "vm")
}

func (c *CLI) Run(ctx context.Context, args []string) (exitCode int) {
	c.stdout.reset()
	c.stderr.reset()
	c.command = "vm"
	c.arguments = append(c.arguments[:0], args...)
	ctx = context.WithValue(ctx, commandNameSinkKey{}, func(command string) { c.command = command })
	defer func() {
		if c.applicationOpen {
			if err := c.closeApplicationRuntime(); err != nil && exitCode == 0 {
				exitCode = c.fail(err)
			}
		} else if c.Store != nil {
			if err := c.Store.Close(); err != nil && exitCode == 0 {
				exitCode = c.fail(err)
			}
		}
		if err := c.stdout.err(); err != nil && exitCode == 0 {
			exitCode = c.fail(outputWriteError("standard output", err))
		}
		if c.stderr.err() != nil && exitCode == 0 {
			exitCode = 1
		}
	}()
	err := c.harness().Run(ctx, append([]string{"vm"}, args...))
	if outputErr := c.stdout.err(); outputErr != nil && (err == nil || errors.Is(err, outputErr)) {
		err = &commandExit{code: 1, cause: outputWriteError("standard output", outputErr)}
	}
	exitCode = commandExitCode(err)
	var commandErr *commandExit
	if errors.As(err, &commandErr) && commandErr.cause != nil {
		c.printError(commandErr.cause)
	} else if err != nil && !errors.As(err, &commandErr) {
		c.printError(err)
	}
	return exitCode
}

func networkAnchor(ctx context.Context, args []string) int {
	if len(args) != 1 || strings.TrimSpace(args[0]) == "" {
		return 2
	}
	<-ctx.Done()
	return 0
}

func (c *CLI) initializeState(ctx context.Context, dir string) error {
	requested, err := state.New(dir)
	if err != nil {
		return err
	}
	if c.useRuntimeFactory {
		return c.initializeApplicationRuntime(ctx, requested.Dir())
	}
	if c.Store != nil && c.Store.Dir() == requested.Dir() {
		c.initializeStateDependencies(c.Store)
		return nil
	}
	if c.Store != nil {
		if err := c.Store.Close(); err != nil {
			return err
		}
	}
	c.Store = requested
	c.initializeStateDependencies(requested)
	return nil
}

func (c *CLI) initializeApplicationRuntime(ctx context.Context, stateDir string) error {
	if c.RuntimeFactory == nil {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "application runtime is unavailable"}
	}
	if c.application.Store != nil && c.applicationDir == stateDir {
		c.Store = c.application.Store
		c.initializeStateDependencies(c.Store)
		return nil
	}
	if c.applicationOpen {
		if err := c.closeApplicationRuntime(); err != nil {
			return err
		}
	} else if c.Store != nil {
		if err := c.Store.Close(); err != nil {
			return err
		}
	}
	workingDir, err := os.Getwd()
	if err != nil {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "command working directory cannot be determined", Cause: err}
	}
	runtime, err := c.RuntimeFactory(ctx, app.Scope{
		StateDir: stateDir, WorkingDir: workingDir,
		Stdin: c.Stdin, Stdout: c.Stdout, Stderr: c.Stderr, Emit: c.emitApplicationEvent,
	})
	if err != nil {
		return err
	}
	if runtime.Store == nil {
		if runtime.Close != nil {
			if closeErr := runtime.Close(); closeErr != nil {
				return errors.Join(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "application runtime did not provide state"}, closeErr)
			}
		}
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "application runtime did not provide state"}
	}
	c.application = runtime
	c.applicationDir = runtime.Store.Dir()
	c.applicationOpen = true
	c.Store = runtime.Store
	c.initializeStateDependencies(c.Store)
	return nil
}

func (c *CLI) closeApplicationRuntime() error {
	closeRuntime := c.application.Close
	c.application = app.Runtime{}
	c.applicationDir = ""
	c.applicationOpen = false
	if closeRuntime == nil {
		return nil
	}
	return closeRuntime()
}

func (c *CLI) initializeProcessApplication(ctx context.Context) error {
	if c.RuntimeFactory == nil {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "application runtime is unavailable"}
	}
	workingDir, err := os.Getwd()
	if err != nil {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "command working directory cannot be determined", Cause: err}
	}
	runtime, err := c.RuntimeFactory(ctx, app.Scope{
		WorkingDir: workingDir, ProcessOnly: true,
		Stdin: c.Stdin, Stdout: c.Stdout, Stderr: c.Stderr, Emit: c.emitApplicationEvent,
	})
	if err != nil {
		return err
	}
	c.application = runtime
	c.applicationOpen = true
	return nil
}

func (c *CLI) initializeStateDependencies(store *state.Store) {
	previous := c.networkRuntimes
	runtimes := vmnetwork.NewRuntimeServices(store)
	c.networkRuntimes = &runtimes
	if c.Network == defaultNetworkManager || previous != nil && c.Network == previous.Attachments {
		c.Network = runtimes.Attachments
	}
	if c.NetworkExports == nil || previous != nil && c.NetworkExports == previous.Exports {
		c.NetworkExports = runtimes.Exports
	}
	if c.PairRuntime == nil || previous != nil && c.PairRuntime == previous.Pairs {
		c.PairRuntime = runtimes.Pairs
	}
	if c.Probes == nil {
		c.Probes = defaultProbeRunner(c.Dialer, store.Dir(), c.probeWarning)
		return
	}
	switch runner := c.Probes.(type) {
	case vmprobe.Runner:
		setSSHProbeStateDir(runner, store.Dir())
		c.Probes = runner
	case *vmprobe.Runner:
		setSSHProbeStateDir(*runner, store.Dir())
	}
}

func defaultProbeRunner(dialer readiness.Dialer, dir string, warn func(error) error) vmprobe.Runner {
	return vmprobe.Runner{Providers: map[string]vmprobe.Provider{
		"ssh":         vmprobe.SSHProvider{Dialer: dialer, StateDir: dir, SSH: toolssh.NewLive(nil, nil, nil)},
		"guest-agent": vmprobe.GuestAgentProvider{},
		"http":        vmprobe.HTTPProvider{Dialer: dialer},
		"cloud-init":  vmprobe.CloudInitProvider{},
	}, Warn: warn}
}

func (c *CLI) probeWarning(err error) error {
	detail := strings.ReplaceAll(err.Error(), "\n", "\n  ")
	return c.writeStderr("warning: probe cleanup failed; retrying\n  %s\n", detail)
}

func (c *CLI) emitApplicationEvent(ctx context.Context, event app.Event) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	switch event.Kind {
	case app.EventMachineWaiting:
		return c.writeStderr("Waiting for vm %s to be ready...\n", event.Machine)
	case app.EventMachineHealthWaiting:
		return c.writeStderr("Waiting for vm %s to be healthy...\n", event.Machine)
	case app.EventWarning:
		if event.Err == nil {
			return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "application warning is empty"}
		}
		return c.probeWarning(event.Err)
	case app.EventImageExporting:
		return c.writeStderr("Exporting %s for %s\n", event.Target, event.Reference)
	case app.EventImagePushing:
		return c.writeStderr("Pushing %s\n", event.Reference)
	case app.EventImagePulling:
		return c.writeStderr("Pulling %s\n", event.Reference)
	case app.EventNetworkExportDrift:
		return c.writeStderr("warning: network %q was exported but its host veth is %s; run `vm network export %s` to repair it\n",
			event.Network, event.State, event.Network)
	default:
		return &diagnostic.Error{
			Code: diagnostic.CodeInvalidInput, Summary: "application event is unsupported",
			Fields: []diagnostic.Field{{Label: "event kind", Value: string(event.Kind)}},
		}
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

func (c *CLI) tapOpen(_ context.Context, args []string) int {
	if len(args) != 2 {
		return 2
	}
	fd, err := strconv.Atoi(args[1])
	if err != nil || fd < 3 {
		return 2
	}
	if err := toolip.SendTapFile(args[0], fd); err != nil {
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "TAP device cannot be opened", Fields: []diagnostic.Field{{Label: "expected path", Value: "/dev/net/tun"}}, Hint: "run 'vm doctor' to inspect host permissions", Cause: err})
	}
	return 0
}

func (c *CLI) reconcileRuntimeState(ctx context.Context) error {
	if c.Reconciler == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err := c.Reconciler.Reconcile(ctx); err != nil {
		if diagnostic.Primary(err) != nil {
			return err
		}
		if diagnostic.IsPrimary(err, context.Canceled) || diagnostic.IsPrimary(err, context.DeadlineExceeded) {
			return err
		}
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "runtime state could not be reconciled", Hint: "inspect machine and network state before retrying", Cause: err}
	}
	return nil
}

func (c *CLI) network(_ context.Context, args []string) int {
	if len(args) == 0 {
		return c.usageFail(requiredInput("network command", "vm network", "vm network <create|list|inspect|export|unexport|reconcile|destroy|pair> [options]"))
	}
	return c.usageFail(unknownSubcommand("network", args[0], "create, list, inspect, export, unexport, reconcile, destroy, or pair"))
}

func (c *CLI) networkCreate(ctx context.Context, args []string, mtu int) int {
	if len(args) != 1 {
		return c.usageFail(requiredInput("network name", "vm network create", "vm network create [--mtu <576-65535>] <name>"))
	}
	if mtu < 576 || mtu > 65535 {
		return c.usageFail(&diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "network MTU is invalid", Fields: []diagnostic.Field{{Label: "received MTU", Value: strconv.Itoa(mtu)}, {Label: "expected range", Value: "576–65535"}}})
	}
	service := c.networkApplicationService()
	if service.Create == nil {
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "network create capability is unavailable"})
	}
	response, err := service.Create(ctx, app.CreateNetworkRequest{Name: args[0], MTU: mtu})
	if err != nil {
		return c.fail(err)
	}
	c.printStdout(response.Network.ID)
	return 0
}

func (c *CLI) networkList(ctx context.Context, args []string) int {
	if len(args) != 0 {
		return c.usageFail(unexpectedArguments("vm network list", args, "vm network list"))
	}
	service := c.networkApplicationService()
	if service.List == nil {
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "network list capability is unavailable"})
	}
	response, err := service.List(ctx, app.ListNetworksRequest{})
	if err != nil {
		return c.fail(err)
	}
	w := tabwriter.NewWriter(c.Stdout, 0, 4, 2, ' ', 0)
	c.printTable(w, "ID\tNAME\tBRIDGE\tMTU\tEXPORT\tRUNTIME\tHOST IFACE\tMAC")
	for _, observation := range response.Observations {
		network := observation.Network
		if observation.Export == nil {
			c.printTablef(w, "%s\t%s\t%s\t%d\t-\t-\t-\t-\n", shortID(network.ID), network.Name, network.Bridge, network.MTU)
			continue
		}
		export := *observation.Export
		c.printTablef(w, "%s\t%s\t%s\t%d\t%s\t%s\t%s\t%s\n", shortID(network.ID), network.Name,
			network.Bridge, network.MTU, export.DesiredState, observation.Runtime, export.HostInterface, export.HostMAC)
	}
	if err := w.Flush(); err != nil {
		return c.fail(err)
	}
	return 0
}

func (c *CLI) networkDestroy(ctx context.Context, args []string) int {
	if len(args) != 1 {
		return c.usageFail(requiredInput("network", "vm network destroy", "vm network destroy <network>"))
	}
	service := c.networkApplicationService()
	if service.Destroy == nil {
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "network destroy capability is unavailable"})
	}
	response, err := service.Destroy(ctx, app.NetworkTargetRequest{Target: args[0]})
	if err != nil {
		return c.fail(err)
	}
	c.printStdout(response.Network.ID)
	return 0
}

func (c *CLI) ensureDefaultNetwork(ctx context.Context) (domain.Network, error) {
	id, err := identifier.New()
	if err != nil {
		return domain.Network{}, err
	}
	network := domain.Network{ID: id, Name: "default", Bridge: vmnetwork.BridgeNameForID(id), MTU: 1500, CreatedAt: time.Now().UTC()}
	return c.Store.EnsureDefaultNetwork(ctx, network)
}

func (c *CLI) networkService() vmnetwork.NetworkService {
	return vmnetwork.NewNetworkService(c.Store, c.Network)
}

func (c *CLI) list(ctx context.Context, args []string, quiet bool) int {
	if len(args) != 0 {
		return c.usageFail(unexpectedArguments("vm list", args, "vm list [-q]"))
	}
	service := c.machineApplicationService()
	if service.List == nil {
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "machine list capability is unavailable"})
	}
	response, err := service.List(ctx, app.ListMachinesRequest{})
	if err != nil {
		return c.fail(err)
	}
	machines := response.Machines
	if quiet {
		for _, machine := range machines {
			c.printStdout(machine.ID)
		}
		return 0
	}
	w := tabwriter.NewWriter(c.Stdout, 0, 4, 2, ' ', 0)
	c.printTable(w, "ID\tNAME\tSTATE\tHEALTH\tIMAGE\tCPUS\tMEMORY\tNETWORKS\tIPS")
	for _, machine := range machines {
		health := "unknown"
		if machine.HealthObservation != nil {
			health = fmt.Sprintf("%s (%s ago)", machine.HealthObservation.Status, time.Since(machine.HealthObservation.ObservedAt).Round(time.Second))
		}
		c.printTablef(w, "%s\t%s\t%s\t%s\t%s\t%d\t%dMiB\t%s\t%s\n",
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

func (c *CLI) clone(ctx context.Context, args []string, name string) int {
	if len(args) != 1 || name == "" {
		return c.usageFail(&diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "clone source and name are required", Fields: []diagnostic.Field{{Label: "command", Value: "vm clone"}, {Label: "usage", Value: "vm clone <machine> --name <new-name>"}}})
	}
	service := c.machineApplicationService()
	if service.Clone == nil {
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "machine clone capability is unavailable"})
	}
	response, err := service.Clone(ctx, app.CloneMachineRequest{Source: args[0], Name: name})
	if err != nil {
		return c.fail(err)
	}
	c.printStdout(response.Machine.ID)
	return 0
}

func (c *CLI) destroy(ctx context.Context, args []string, force bool) int {
	if len(args) == 0 {
		return c.usageFail(requiredInput("machine", "vm destroy", "vm destroy [-f] <machine> [machine...]"))
	}
	service := c.machineApplicationService()
	if service.Destroy == nil {
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "machine destroy capability is unavailable"})
	}
	response, err := service.Destroy(ctx, app.DestroyMachinesRequest{Targets: args, Force: force})
	for _, machine := range response.Machines {
		c.printStdout(machine.ID)
	}
	if err != nil {
		return c.fail(err)
	}
	return 0
}

func (c *CLI) fail(err error) int {
	c.printError(err)
	if structured := diagnostic.Primary(err); structured != nil && structured.Code == diagnostic.CodeInvalidInput {
		return 2
	}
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

func (c *CLI) printError(err error) {
	if structured := diagnostic.Primary(err); structured != nil {
		c.printStderrf("vm: %s\n", structured.Error())
		return
	}
	var structured *diagnostic.Error
	fields := []diagnostic.Field(nil)
	if c.command != "" {
		fields = append(fields, diagnostic.Field{Label: "command", Value: c.command})
	}
	switch {
	case diagnostic.IsPrimary(err, context.DeadlineExceeded):
		structured = &diagnostic.Error{Code: diagnostic.CodeTimeout, Summary: "operation timed out", Fields: fields, Hint: "retry the command or increase its timeout", Cause: err}
	case diagnostic.IsPrimary(err, context.Canceled):
		structured = &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "operation was canceled", Fields: fields, Cause: err}
	case diagnostic.IsPrimary(err, os.ErrPermission):
		structured = &diagnostic.Error{Code: diagnostic.CodePermission, Summary: "command cannot access a required resource", Fields: fields, Hint: "inspect the resource ownership and permissions before retrying", Cause: err}
	case diagnostic.IsPrimary(err, os.ErrNotExist):
		structured = &diagnostic.Error{Code: diagnostic.CodeNotFound, Summary: "command requires a resource that was not found", Fields: fields, Cause: err}
	default:
		summary := err.Error()
		if summary == "" {
			summary = "command failed"
		}
		structured = &diagnostic.Error{Code: diagnostic.CodeInternal, Summary: summary, Fields: fields, Cause: err}
	}
	c.printStderrf("vm: %s\n", structured.Error())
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

func Main(ctx context.Context) {
	os.Exit(ExitCode(ctx))
}

func ExitCode(ctx context.Context) int {
	return ExitCodeWithRuntimeFactory(ctx, nil)
}

// ExitCodeWithRuntimeFactory executes the process arguments with an injected
// application runtime factory.
func ExitCodeWithRuntimeFactory(ctx context.Context, factory app.RuntimeFactory) int {
	arguments := os.Args[1:]
	if shouldUseDaemon(arguments, os.Geteuid(), os.Getenv(vmd.ChildEnvironment)) {
		stateDirectory, err := resolveDaemonStateDirectory(arguments)
		if err != nil {
			command := New(os.Stdout, os.Stderr)
			return command.fail(err)
		}
		client := vmd.NewClient()
		client.StateDirectory = stateDirectory
		code, err := client.Execute(ctx, arguments, os.Stdin, os.Stdout, os.Stderr)
		if err != nil {
			command := New(os.Stdout, os.Stderr)
			return command.fail(err)
		}
		return code
	}
	if factory == nil {
		return New(os.Stdout, os.Stderr).Run(ctx, arguments)
	}
	return NewWithRuntimeFactory(os.Stdout, os.Stderr, factory).Run(ctx, arguments)
}

func resolveDaemonStateDirectory(arguments []string) (string, error) {
	var directory string
	for index := 0; index < len(arguments); index++ {
		argument := arguments[index]
		switch {
		case argument == "--state-dir":
			if index+1 >= len(arguments) || strings.TrimSpace(arguments[index+1]) == "" {
				return "", &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "state directory path is required", Fields: []diagnostic.Field{{Label: "option", Value: "--state-dir"}, {Label: "expected", Value: "a non-empty path after '--state-dir'"}}}
			}
			index++
			directory = arguments[index]
		case strings.HasPrefix(argument, "--state-dir="):
			directory = strings.TrimPrefix(argument, "--state-dir=")
			if strings.TrimSpace(directory) == "" {
				return "", &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "state directory path is required", Fields: []diagnostic.Field{{Label: "option", Value: "--state-dir"}, {Label: "expected", Value: "a non-empty path after '--state-dir='"}}}
			}
		}
	}
	if directory == "" {
		config, err := projectconfig.Discover("")
		if err != nil {
			return "", err
		}
		directory = config.StateDir
	}
	if directory == "" {
		var err error
		directory, err = state.DefaultDir()
		if err != nil {
			return "", err
		}
	}
	absolute, err := filepath.Abs(directory)
	if err != nil {
		return "", &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "state directory path is invalid", Fields: []diagnostic.Field{{Label: "received path", Value: directory}}, Cause: err}
	}
	return filepath.Clean(absolute), nil
}

func shouldUseDaemon(arguments []string, effectiveUID int, childMarker string) bool {
	return effectiveUID != 0 && childMarker != "1" && vmd.UsesDaemon(arguments)
}
