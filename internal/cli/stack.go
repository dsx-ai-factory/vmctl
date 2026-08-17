package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"text/tabwriter"
	"time"

	vmbackend "github.com/awrenn/vm/internal/backend"
	"github.com/awrenn/vm/internal/diagnostic"
	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/guestenv"
	"github.com/awrenn/vm/internal/identifier"
	"github.com/awrenn/vm/internal/lifecycle"
	vmnetwork "github.com/awrenn/vm/internal/network"
	vmstack "github.com/awrenn/vm/internal/stack"
	profileapi "github.com/awrenn/vm/pkg/profile"
)

func (c *CLI) stack(args []string) int {
	if len(args) == 0 {
		return c.usageFail(&diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "stack command is required", Fields: []diagnostic.Field{{Label: "usage", Value: "vm stack <validate|config|build|up|ps|stop|down> [-f vm.yaml]"}}, Hint: "run 'vm help' to see available commands"})
	}
	command := args[0]
	if command == "ls" {
		command = "ps"
	}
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
	flags := flag.NewFlagSet("stack "+command, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	file := flags.String("f", "vm.yaml", "stack YAML file")
	buildImages := false
	forceDown := false
	checkHealth := false
	quiet := false
	checkTimeout := 2 * time.Minute
	if command == "up" {
		flags.BoolVar(&buildImages, "build", false, "rebuild all stack images")
	}
	if command == "down" {
		flags.BoolVar(&forceDown, "force", false, "force immediate termination of running VMs")
	}
	if command == "ps" {
		flags.BoolVar(&checkHealth, "check", false, "actively check VM health probes")
		flags.BoolVar(&quiet, "q", false, "with --check, print stable name and health fields only")
		flags.BoolVar(&quiet, "quiet", false, "with --check, print stable name and health fields only")
		flags.DurationVar(&checkTimeout, "timeout", 2*time.Minute, "overall health-check deadline")
	}
	if err := flags.Parse(args[1:]); err != nil {
		return c.usageFail(flagParseError("vm stack "+command, err))
	}
	if command != "build" && command != "stop" && flags.NArg() != 0 {
		return c.usageFail(unexpectedArguments("vm stack "+command, flags.Args(), "vm stack "+command+" [-f vm.yaml]"))
	}
	if command == "ps" && quiet && !checkHealth {
		return c.usageFail(&diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "option requires another option", Fields: []diagnostic.Field{{Label: "command", Value: "vm stack ps"}, {Label: "option", Value: "--quiet"}, {Label: "required option", Value: "--check"}}})
	}
	if command == "ps" && checkTimeout <= 0 {
		return c.usageFail(&diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "timeout must be greater than zero", Fields: []diagnostic.Field{{Label: "command", Value: "vm stack ps"}, {Label: "received timeout", Value: checkTimeout.String()}}})
	}
	config, err := vmstack.Load(*file)
	if err != nil {
		return c.fail(err)
	}
	if command == "up" || command == "ps" || command == "stop" || command == "down" {
		if err := c.reconcileRuntimeState(); err != nil {
			return c.fail(err)
		}
	}
	switch command {
	case "validate":
		fmt.Fprintf(c.Stdout, "%s is valid\n", config.Source)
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
		return c.stackBuild(config, flags.Args())
	case "up":
		return c.stackUp(config, buildImages)
	case "ps":
		return c.stackPS(config, checkHealth, quiet, checkTimeout)
	case "stop":
		return c.stackStop(config, flags.Args())
	case "down":
		return c.stackDown(config, forceDown)
	}
	return 2
}

func (c *CLI) stackBuild(config vmstack.Config, selected []string) int {
	if len(selected) == 0 {
		for _, tag := range vmstack.SortedKeys(config.Images) {
			if code := c.build([]string{"-t", tag, config.Images[tag].Build}); code != 0 {
				return code
			}
		}
		profiles := make(map[string]struct{})
		for _, vm := range config.VMs {
			if vm.Profile != "" && strings.Contains(vm.Profile, "/") {
				profiles[vm.Profile] = struct{}{}
			}
		}
		for _, name := range vmstack.SortedKeys(profiles) {
			if code := c.profileBuild([]string{name}); code != 0 {
				return code
			}
		}
		return 0
	}
	for _, target := range selected {
		if image, ok := config.Images[target]; ok {
			if code := c.build([]string{"-t", target, image.Build}); code != 0 {
				return code
			}
			continue
		}
		if vm, ok := config.VMs[target]; ok && vm.Profile != "" {
			if code := c.profileBuild([]string{vm.Profile}); code != 0 {
				return code
			}
			continue
		}
		if strings.Contains(target, "/") {
			if code := c.profileBuild([]string{target}); code != 0 {
				return code
			}
			continue
		}
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeNotFound, Summary: "stack build target not found", Fields: []diagnostic.Field{{Label: "stack", Value: config.Name}, {Label: "requested target", Value: target}}, Hint: "select a declared image, a profiled VM, or a qualified profile"})
	}
	return 0
}

func (c *CLI) stackUp(config vmstack.Config, rebuild bool) int {
	resolvedEnvironments := make(map[string]map[string]string, len(config.VMs))
	for _, name := range vmstack.SortedKeys(config.VMs) {
		resolved, err := config.VMs[name].ResolveEnv(os.LookupEnv)
		if err != nil {
			var missing *vmstack.MissingEnvironmentError
			if errors.As(err, &missing) {
				return c.fail(&diagnostic.Error{Code: diagnostic.CodeNotFound, Summary: "required environment variable is not set", Fields: []diagnostic.Field{{Label: "stack", Value: config.Name}, {Label: "machine", Value: name}, {Label: "guest variable", Value: missing.Guest}, {Label: "expected host variable", Value: missing.Host}}, Hint: fmt.Sprintf("set '%s' before running 'vm stack up'", missing.Host), Cause: err})
			}
			return c.fail(err)
		}
		resolvedEnvironments[name] = resolved
	}
	if rebuild {
		if code := c.stackBuild(config, nil); code != 0 {
			return code
		}
	} else {
		for _, tag := range vmstack.SortedKeys(config.Images) {
			if _, err := c.Store.ResolveImage(tag); err != nil {
				if !errors.Is(err, identifier.ErrNotFound) {
					return c.fail(err)
				}
				if code := c.stackBuild(config, []string{tag}); code != 0 {
					return code
				}
			}
		}
	}
	profileDefinitions := make(map[string]*profileapi.Definition, len(config.VMs))
	profileCtx, profileCancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer profileCancel()
	for _, name := range vmstack.SortedKeys(config.VMs) {
		vm := config.VMs[name]
		definition, _, err := c.resolveProfileImage(profileCtx, vm.Profile, vm.Image, true)
		if err != nil {
			return c.fail(err)
		}
		profileDefinitions[name] = definition
		if definition != nil && len(definition.NICs) != 0 && !profileNICCountValid(*definition, len(vm.NICs)) {
			return c.fail(profileNICCountError(*definition, len(vm.NICs)))
		}
		if definition != nil && len(definition.Environment) != 0 {
			combined := maps.Clone(definition.Environment)
			maps.Copy(combined, resolvedEnvironments[name])
			if err := guestenv.Validate(combined); err != nil {
				return c.fail(err)
			}
			resolvedEnvironments[name] = combined
		}
	}
	for _, localName := range vmstack.SortedKeys(config.Networks) {
		networkConfig := config.Networks[localName]
		actualName := stackNetworkName(localName, networkConfig)
		existing, err := c.Store.ResolveNetwork(actualName)
		if err == nil {
			if networkConfig.External {
				continue
			}
			if existing.Stack != config.Name {
				return c.fail(stackAdoptionError("network", actualName, existing.Stack, config.Name))
			}
			mtu := networkConfig.MTU
			if mtu == 0 {
				mtu = 1500
			}
			if existing.MTU != mtu {
				return c.fail(&diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "stack network configuration changed", Fields: []diagnostic.Field{{Label: "network", Value: actualName}, {Label: "current MTU", Value: fmt.Sprint(existing.MTU)}, {Label: "requested MTU", Value: fmt.Sprint(mtu)}}, Hint: "run 'vm stack down' before recreating it"})
			}
			continue
		}
		if !errors.Is(err, identifier.ErrNotFound) {
			return c.fail(err)
		}
		if networkConfig.External {
			return c.fail(&diagnostic.Error{Code: diagnostic.CodeNotFound, Summary: "external network not found", Fields: []diagnostic.Field{{Label: "stack", Value: config.Name}, {Label: "requested network", Value: actualName}}, Hint: "create the network before running the stack"})
		}
		mtu := networkConfig.MTU
		if mtu == 0 {
			mtu = 1500
		}
		c.stackOwner = config.Name
		code := c.network([]string{"create", "--mtu", fmt.Sprint(mtu), actualName})
		c.stackOwner = ""
		if code != 0 {
			return code
		}
	}
	order, _ := config.VMOrder()
	for _, name := range order {
		vm := config.VMs[name]
		existing, err := c.Store.Resolve(name)
		if err == nil {
			if existing.Stack != config.Name {
				return c.fail(stackAdoptionError("machine", name, existing.Stack, config.Name))
			}
			if err := matchesStackVM(existing, config, vm, profileDefinitions[name], resolvedEnvironments[name]); err != nil {
				return c.fail(err)
			}
			if existing.State == domain.MachineStopped {
				if code := c.lifecycle("start", []string{existing.ID}, vmbackend.StartOptions{WaitForCloudInit: vm.WaitReady}); code != 0 {
					return code
				}
			}
			if vm.WaitReady {
				if err := c.waitStackReady(existing.ID, vm.ReadyTimeout); err != nil {
					return c.fail(err)
				}
			}
			continue
		}
		if !errors.Is(err, identifier.ErrNotFound) {
			return c.fail(err)
		}
		runArgs := []string{"--name", name}
		for _, nic := range vm.NICs {
			network := nic.Network
			if network != "default" {
				network = stackNetworkName(network, config.Networks[network])
			}
			runArgs = append(runArgs, "--network", network)
			if nic.IP != "" {
				runArgs = append(runArgs, "--ip", network+":"+nic.IP)
			}
			if nic.MAC != "" {
				runArgs = append(runArgs, "--mac", network+":"+nic.MAC)
			}
		}
		if vm.Profile != "" {
			runArgs = append(runArgs, "--profile", vm.Profile)
		}
		if vm.CPUs != 0 {
			runArgs = append(runArgs, "--cpus", fmt.Sprint(vm.CPUs))
		}
		if vm.MemoryMiB != 0 {
			runArgs = append(runArgs, "--memory", fmt.Sprint(vm.MemoryMiB))
		}
		if vm.AllowEgress {
			runArgs = append(runArgs, "--allow-egress")
		}
		for _, publication := range vm.Publish {
			runArgs = append(runArgs, "--publish", fmt.Sprintf("%d:%d", publication.HostPort, publication.GuestPort))
		}
		if vm.WaitReady {
			runArgs = append(runArgs, "--wait-ready")
		}
		if vm.ReadyTimeout != "" {
			runArgs = append(runArgs, "--ready-timeout", vm.ReadyTimeout)
		}
		if image := config.ImageFor(vm); image != "" {
			runArgs = append(runArgs, image)
		}
		c.stackOwner = config.Name
		if vm.Probes != nil {
			c.stackProbeOverride = vm.Probes.Override
		}
		c.stackEnv = resolvedEnvironments[name]
		code := c.run(runArgs)
		c.stackOwner = ""
		c.stackProbeOverride = nil
		c.stackEnv = nil
		if code != 0 {
			return code
		}
	}
	if err := c.warnStackExportDrift(config); err != nil {
		return c.fail(err)
	}
	if err := c.warnStackPairDrift(config); err != nil {
		return c.fail(err)
	}
	return 0
}

func (c *CLI) warnStackPairDrift(config vmstack.Config) error {
	deployment, err := c.Store.StackDeploymentBySource(config.Source)
	if errors.Is(err, identifier.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	pair, err := c.Store.StackPairForDeployment(deployment.ID)
	if errors.Is(err, identifier.ErrNotFound) {
		return nil
	}
	if err != nil || pair.State != domain.PairPaired {
		return err
	}
	drifted := pair.OperationState != domain.PairReady || pair.NamespacePID < 1
	pairNamespace := ""
	if !drifted {
		pairNamespace, err = os.Readlink(fmt.Sprintf("/proc/%d/ns/net", pair.NamespacePID))
		drifted = err != nil
	}
	if !drifted {
		machines, listErr := c.Store.List()
		if listErr != nil {
			return listErr
		}
		for _, machine := range machines {
			if machine.Stack != config.Name || machine.State == domain.MachineStopped || machine.Runtime == nil || machine.Runtime.NamespacePID < 1 {
				continue
			}
			machineNamespace, readErr := os.Readlink(fmt.Sprintf("/proc/%d/ns/net", machine.Runtime.NamespacePID))
			if readErr == nil && machineNamespace != pairNamespace {
				drifted = true
				break
			}
		}
	}
	if drifted {
		fmt.Fprintf(c.Stderr, "warning: network pair %s is not realized in the active vm namespace; run `sudo vm --state-dir %q network pair reconcile %s`\n",
			pair.ID, c.Store.Dir(), pair.ID)
	}
	return nil
}

func (c *CLI) warnStackExportDrift(config vmstack.Config) error {
	manager, ok := c.Network.(vmnetwork.ExportManager)
	if !ok {
		return nil
	}
	networks, err := c.Store.ListNetworks()
	if err != nil {
		return err
	}
	wanted := make(map[string]struct{})
	for localName, networkConfig := range config.Networks {
		wanted[stackNetworkName(localName, networkConfig)] = struct{}{}
	}
	for _, vm := range config.VMs {
		for _, nic := range vm.NICs {
			name := nic.Network
			if name != "default" {
				name = stackNetworkName(name, config.Networks[name])
			}
			wanted[name] = struct{}{}
		}
	}
	for _, network := range networks {
		if network.Stack == config.Name {
			wanted[network.Name] = struct{}{}
		}
	}
	exports, err := c.Store.ListNetworkExports()
	if err != nil {
		return err
	}
	exportsByNetwork := make(map[string]domain.NetworkExport, len(exports))
	for _, export := range exports {
		exportsByNetwork[export.NetworkID] = export
	}
	for _, network := range networks {
		if _, used := wanted[network.Name]; !used {
			continue
		}
		export, exists := exportsByNetwork[network.ID]
		if !exists || export.DesiredState != domain.ExportVisible {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		observed, observeErr := manager.Observe(ctx, network, export)
		cancel()
		if observeErr != nil {
			return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "network export could not be inspected", Fields: []diagnostic.Field{{Label: "network", Value: network.Name}}, Cause: observeErr}
		}
		if observed == domain.ExportRuntimePresent || observed == domain.ExportRuntimeAttached {
			continue
		}
		fmt.Fprintf(c.Stderr, "warning: network %q was exported but its host veth is %s; run `vm network export %s` to repair it\n",
			network.Name, observed, network.Name)
	}
	return nil
}

func matchesStackVM(machine domain.Machine, config vmstack.Config, vm vmstack.VMConfig, definition *profileapi.Definition, resolvedEnv map[string]string) error {
	if (vm.Image != "" && machine.Image != config.ImageFor(vm)) || len(machine.NICs) != len(vm.NICs) || len(machine.Publications) != len(vm.Publish) {
		return stackMachineChanged(machine.Name, "machine configuration")
	}
	expectedEgress := vm.AllowEgress || (definition != nil && definition.AllowEgress)
	if machine.AllowEgress != expectedEgress {
		return stackMachineChanged(machine.Name, "egress configuration")
	}
	for index, desired := range vm.Publish {
		actual := machine.Publications[index]
		if actual.ListenAddress != "127.0.0.1" || actual.HostPort != desired.HostPort || actual.GuestPort != desired.GuestPort || actual.Protocol != desired.Protocol {
			return stackMachineChanged(machine.Name, "port publications")
		}
	}
	for index, desired := range vm.NICs {
		network := desired.Network
		if network != "default" {
			network = stackNetworkName(network, config.Networks[network])
		}
		actual := machine.NICs[index]
		if actual.NetworkName != network || actual.IP != desired.IP || (desired.MAC != "" && actual.MAC != desired.MAC) {
			return stackMachineChanged(machine.Name, "network configuration")
		}
	}
	if vm.Profile != "" && machine.Profile != vm.Profile {
		return stackMachineChanged(machine.Name, "profile")
	}
	if definition != nil && machine.ProfileDefinitionDigest != definition.DefinitionDigest {
		return stackMachineChanged(machine.Name, "profile definition")
	}
	if vm.CPUs != 0 && machine.CPUs != vm.CPUs {
		return stackMachineChanged(machine.Name, "CPU count")
	}
	if vm.MemoryMiB != 0 && machine.MemoryMiB != vm.MemoryMiB {
		return stackMachineChanged(machine.Name, "memory")
	}
	var override *domain.ProbeOverride
	if vm.Probes != nil {
		override = vm.Probes.Override
	}
	if !reflect.DeepEqual(machine.ProbeOverride, override) {
		return stackMachineChanged(machine.Name, "probe override")
	}
	if !maps.Equal(machine.Env, resolvedEnv) {
		return &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "stack machine configuration changed", Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "changed field", Value: "environment"}}, Hint: "run 'vm stack down' before recreating it"}
	}
	return nil
}

func stackMachineChanged(machine, field string) error {
	return &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "stack machine configuration changed", Fields: []diagnostic.Field{{Label: "machine", Value: machine}, {Label: "changed field", Value: field}}, Hint: "run 'vm stack down' before recreating it"}
}

func stackAdoptionError(resource, name, owner, requestedStack string) error {
	if owner == "" {
		return &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "stack cannot adopt an existing " + resource, Fields: []diagnostic.Field{{Label: resource, Value: name}, {Label: "existing owner", Value: "unmanaged"}, {Label: "requested stack", Value: requestedStack}}, Hint: "rename or destroy the existing " + resource}
	}
	return &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "stack cannot adopt a resource owned by another stack", Fields: []diagnostic.Field{{Label: resource, Value: name}, {Label: "existing stack", Value: owner}, {Label: "requested stack", Value: requestedStack}}, Hint: "use the owning stack file to remove or rename the existing resource"}
}

func stackNetworkName(local string, network vmstack.NetworkConfig) string {
	if network.Name != "" {
		return network.Name
	}
	return local
}

func (c *CLI) waitStackReady(target, rawTimeout string) error {
	timeout := 30 * time.Minute
	if rawTimeout != "" {
		timeout, _ = time.ParseDuration(rawTimeout)
	}
	machine, err := c.Store.Resolve(target)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	if c.Ready != nil {
		return c.Ready.Wait(ctx, machine)
	}
	observation, waitErr := c.Probes.Wait(ctx, machine, "readiness")
	if saveErr := c.saveObservation(machine.ID, observation); saveErr != nil {
		return saveErr
	}
	return waitErr
}

func (c *CLI) stackPS(config vmstack.Config, checkHealth, quiet bool, timeout time.Duration) int {
	machines, err := c.Store.List()
	if err != nil {
		return c.fail(err)
	}
	machines = stackMachines(config.Name, machines)
	if checkHealth {
		return c.stackPSCheck(machines, quiet, timeout)
	}
	w := tabwriter.NewWriter(c.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "NAME\tSTATE\tIMAGE\tNETWORKS")
	for _, machine := range machines {
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", machine.Name, machine.State, machine.Image, machineNetworks(machine))
	}
	if err := w.Flush(); err != nil {
		return c.fail(err)
	}
	return 0
}

const stackHealthConcurrency = 8

type stackHealthResult struct {
	machine domain.Machine
	status  string
	detail  string
	err     error
}

func stackMachines(stackName string, machines []domain.Machine) []domain.Machine {
	selected := make([]domain.Machine, 0, len(machines))
	for _, machine := range machines {
		if machine.Stack == stackName {
			selected = append(selected, machine)
		}
	}
	sort.Slice(selected, func(i, j int) bool { return selected[i].Name < selected[j].Name })
	return selected
}

func (c *CLI) stackPSCheck(machines []domain.Machine, quiet bool, timeout time.Duration) int {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	results := make([]stackHealthResult, len(machines))
	jobs := make(chan int)
	workerCount := min(stackHealthConcurrency, len(machines))
	var workers sync.WaitGroup
	workers.Add(workerCount)
	for range workerCount {
		go func() {
			defer workers.Done()
			for index := range jobs {
				results[index] = c.checkStackMachineHealth(ctx, machines[index])
			}
		}()
	}
	for index := range machines {
		jobs <- index
	}
	close(jobs)
	workers.Wait()

	for _, result := range results {
		if result.err != nil {
			return c.fail(result.err)
		}
	}

	failed := false
	if quiet {
		for _, result := range results {
			fmt.Fprintf(c.Stdout, "%s\t%s\n", result.machine.Name, result.status)
			failed = failed || result.status != string(domain.ProbeHealthy)
		}
	} else {
		w := tabwriter.NewWriter(c.Stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(w, "NAME\tSTATE\tHEALTH\tIMAGE\tNETWORKS\tDETAIL")
		for _, result := range results {
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n",
				result.machine.Name, result.machine.State, result.status, result.machine.Image,
				machineNetworks(result.machine), oneLine(result.detail))
			failed = failed || result.status != string(domain.ProbeHealthy)
		}
		if err := w.Flush(); err != nil {
			return c.fail(err)
		}
	}
	if failed {
		return 1
	}
	return 0
}

func (c *CLI) checkStackMachineHealth(ctx context.Context, machine domain.Machine) stackHealthResult {
	result := stackHealthResult{machine: machine}
	if machine.State != domain.MachineRunning {
		result.status = string(machine.State)
		result.detail = "QEMU is not running"
		return result
	}
	if machine.Probes == nil || machine.Probes.Health == nil {
		result.status = string(domain.ProbeUnknown)
		result.detail = "no health probe registered"
		return result
	}
	if c.Probes == nil {
		result.status = string(domain.ProbeUnavailable)
		result.detail = "probe runner is unavailable"
		return result
	}
	observation := c.Probes.Check(ctx, machine, "health")
	result.status = string(observation.Status)
	result.detail = observation.Detail
	if err := c.saveObservation(machine.ID, observation); err != nil {
		result.err = err
	}
	return result
}

func oneLine(value string) string {
	return strings.NewReplacer("\r", " ", "\n", " ", "\t", " ").Replace(value)
}

func (c *CLI) stackStop(config vmstack.Config, selected []string) int {
	wanted := map[string]bool{}
	for _, name := range selected {
		if _, ok := config.VMs[name]; !ok {
			return c.fail(&diagnostic.Error{Code: diagnostic.CodeNotFound, Summary: "stack machine not found", Fields: []diagnostic.Field{{Label: "stack", Value: config.Name}, {Label: "requested machine", Value: name}}})
		}
		wanted[name] = true
	}
	order, _ := config.VMOrder()
	for i := len(order) - 1; i >= 0; i-- {
		name := order[i]
		if len(wanted) > 0 && !wanted[name] {
			continue
		}
		machine, err := c.Store.Resolve(name)
		if errors.Is(err, identifier.ErrNotFound) {
			continue
		}
		if err != nil {
			return c.fail(err)
		}
		if machine.Stack != config.Name {
			return c.fail(&diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "machine is owned by another stack", Fields: []diagnostic.Field{{Label: "machine", Value: name}, {Label: "requested stack", Value: config.Name}, {Label: "existing stack", Value: machine.Stack}}, Hint: "use the owning stack file to manage the machine"})
		}
		if machine.State != domain.MachineStopped {
			if code := c.lifecycle("stop", []string{machine.ID}); code != 0 {
				return code
			}
		}
	}
	return 0
}

func (c *CLI) stackDown(config vmstack.Config, force bool) int {
	deployment, deploymentErr := c.Store.StackDeploymentBySource(config.Source)
	if deploymentErr == nil {
		pair, pairErr := c.Store.StackPairForDeployment(deployment.ID)
		if pairErr == nil && pair.State == domain.PairPaired && len(pair.Segments) != 0 {
			retry, executableErr := c.privilegedVMCommand("network", "pair", "remove", pair.ID)
			return c.fail(&diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "stack cannot be removed while cross-node networks use a pair", Fields: []diagnostic.Field{{Label: "stack", Value: config.Name}, {Label: "network pair", Value: pair.ID}}, Hint: fmt.Sprintf("run '%s' first, then retry stack destruction", retry), Related: []error{executableErr}})
		}
		if pairErr != nil && !errors.Is(pairErr, identifier.ErrNotFound) {
			return c.fail(pairErr)
		}
	} else if !errors.Is(deploymentErr, identifier.ErrNotFound) {
		return c.fail(deploymentErr)
	}
	machines, err := c.Store.List()
	if err != nil {
		return c.fail(err)
	}
	for i := len(machines) - 1; i >= 0; i-- {
		machine := machines[i]
		if machine.Stack == config.Name && machine.State != domain.MachineStopped {
			if force {
				ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
				_, err := (lifecycle.Service{Store: c.Store, Backend: c.Backend, Network: c.Network}).Kill(ctx, machine.ID)
				cancel()
				if err != nil {
					return c.fail(err)
				}
			} else if code := c.lifecycle("stop", []string{machine.ID}); code != 0 {
				return code
			}
		}
	}
	for _, machine := range machines {
		if machine.Stack != config.Name {
			continue
		}
		current, err := c.Store.Resolve(machine.ID)
		if err != nil {
			return c.fail(err)
		}
		if err := c.clearPublications(current); err != nil {
			return c.fail(err)
		}
		removed, err := c.Store.Remove(current.ID)
		if err != nil {
			return c.fail(err)
		}
		if err := os.RemoveAll(filepath.Join(c.Store.Dir(), "machines", removed.ID)); err != nil {
			return c.fail(err)
		}
		fmt.Fprintln(c.Stdout, removed.ID)
	}
	networks, err := c.Store.ListNetworks()
	if err != nil {
		return c.fail(err)
	}
	sort.Slice(networks, func(i, j int) bool { return strings.Compare(networks[i].Name, networks[j].Name) > 0 })
	for _, network := range networks {
		if network.Stack != config.Name {
			continue
		}
		removed, err := c.Store.RemoveNetwork(network.ID)
		if err != nil {
			return c.fail(err)
		}
		if c.Network != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			err = c.Network.Destroy(ctx, removed)
			cancel()
			if err != nil {
				if rollbackErr := c.Store.AddNetwork(removed); rollbackErr != nil {
					return c.fail(&diagnostic.Error{Code: diagnostic.CodeInternal, Summary: "network runtime and saved state may disagree", Fields: []diagnostic.Field{{Label: "network", Value: removed.Name}, {Label: "operation", Value: "delete"}, {Label: "saved state", Value: "network may be absent"}, {Label: "possible runtime state", Value: "network may still exist"}}, Hint: "inspect the network runtime and state database before retrying", Cause: err, Related: []error{rollbackErr}})
				}
				var privilege *vmnetwork.HostPrivilegeError
				if errors.As(err, &privilege) {
					arguments := []string{"stack", "down"}
					if force {
						arguments = append(arguments, "--force")
					}
					arguments = append(arguments, "-f", config.Source)
					retry, executableErr := c.privilegedVMCommand(arguments...)
					return c.fail(&diagnostic.Error{Code: diagnostic.CodePermission, Summary: "host privileges are required to delete the stack network", Fields: []diagnostic.Field{{Label: "network", Value: removed.Name}, {Label: "required capability", Value: privilege.RequiredCapability()}, {Label: "recovery", Value: "the network record was restored"}}, Hint: fmt.Sprintf("retry stack destruction with '%s'", retry), Cause: err, Related: []error{executableErr}})
				}
				return c.fail(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "network could not be deleted", Fields: []diagnostic.Field{{Label: "network", Value: removed.Name}, {Label: "stage", Value: "remove network runtime"}, {Label: "recovery", Value: "the network record was restored"}}, Hint: "inspect the network runtime before retrying", Cause: err})
			}
		}
		fmt.Fprintln(c.Stdout, removed.ID)
	}
	return 0
}

func (c *CLI) privilegedVMCommand(arguments ...string) (string, error) {
	executable, err := os.Executable()
	if err != nil {
		executable = "vm"
	}
	command := []string{"sudo", shellArgument(executable), "--state-dir", shellArgument(c.Store.Dir())}
	for _, argument := range arguments {
		command = append(command, shellArgument(argument))
	}
	return strings.Join(command, " "), err
}
