package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"text/tabwriter"
	"time"

	"github.com/awrenn/vm/internal/diagnostic"
	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/identifier"
	"github.com/awrenn/vm/internal/lifecycle"
	vmnetwork "github.com/awrenn/vm/internal/network"
	vmstack "github.com/awrenn/vm/internal/stack"
)

func (c *CLI) stack(args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(c.Stderr, "usage: vm stack <validate|config|build|up|ps|stop|down> [-f vm.yaml]")
		return 2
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
	flags.SetOutput(c.Stderr)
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
		return 2
	}
	if command != "build" && command != "stop" && flags.NArg() != 0 {
		fmt.Fprintf(c.Stderr, "vm: stack %s does not accept resource arguments\n", command)
		return 2
	}
	if command == "ps" && quiet && !checkHealth {
		fmt.Fprintln(c.Stderr, "vm: stack ps --quiet requires --check")
		return 2
	}
	if command == "ps" && checkTimeout <= 0 {
		fmt.Fprintln(c.Stderr, "vm: stack ps --timeout must be positive")
		return 2
	}
	config, err := vmstack.Load(*file)
	if err != nil {
		return c.fail(err)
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
	names := selected
	if len(names) == 0 {
		names = vmstack.SortedKeys(config.Images)
	}
	for _, tag := range names {
		image, ok := config.Images[tag]
		if !ok {
			return c.fail(fmt.Errorf("unknown image %q", tag))
		}
		if code := c.build([]string{"-t", tag, image.Build}); code != 0 {
			return code
		}
	}
	return 0
}

func (c *CLI) stackUp(config vmstack.Config, rebuild bool) int {
	resolvedEnvironments := make(map[string]map[string]string, len(config.VMs))
	for _, name := range vmstack.SortedKeys(config.VMs) {
		resolved, err := config.VMs[name].ResolveEnv(os.LookupEnv)
		if err != nil {
			return c.fail(fmt.Errorf("VM %q env: %w", name, err))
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
	for _, localName := range vmstack.SortedKeys(config.Networks) {
		networkConfig := config.Networks[localName]
		actualName := stackNetworkName(localName, networkConfig)
		existing, err := c.Store.ResolveNetwork(actualName)
		if err == nil {
			if networkConfig.External {
				continue
			}
			if existing.Stack != config.Name {
				return c.fail(fmt.Errorf("network %q already exists and is not owned by stack %q", actualName, config.Name))
			}
			mtu := networkConfig.MTU
			if mtu == 0 {
				mtu = 1500
			}
			if existing.MTU != mtu {
				return c.fail(fmt.Errorf("network %q has MTU %d, want %d; run stack down before changing it", actualName, existing.MTU, mtu))
			}
			continue
		}
		if !errors.Is(err, identifier.ErrNotFound) {
			return c.fail(err)
		}
		if networkConfig.External {
			return c.fail(fmt.Errorf("external network %q does not exist", actualName))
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
				return c.fail(fmt.Errorf("machine %q already exists and is not owned by stack %q", name, config.Name))
			}
			if err := matchesStackVM(existing, config, vm, resolvedEnvironments[name]); err != nil {
				return c.fail(err)
			}
			if existing.State == domain.MachineStopped {
				if code := c.lifecycle("start", []string{existing.ID}); code != 0 {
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
		runArgs = append(runArgs, config.ImageFor(vm))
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
			return fmt.Errorf("inspect network %q export: %w", network.Name, observeErr)
		}
		if observed == domain.ExportRuntimePresent || observed == domain.ExportRuntimeAttached {
			continue
		}
		fmt.Fprintf(c.Stderr, "warning: network %q was exported but its host veth is %s; run `vm network export %s` to repair it\n",
			network.Name, observed, network.Name)
	}
	return nil
}

func matchesStackVM(machine domain.Machine, config vmstack.Config, vm vmstack.VMConfig, resolvedEnv map[string]string) error {
	if machine.Image != config.ImageFor(vm) || machine.AllowEgress != vm.AllowEgress || len(machine.NICs) != len(vm.NICs) || len(machine.Publications) != len(vm.Publish) {
		return fmt.Errorf("machine %q configuration changed; run stack down before recreating it", machine.Name)
	}
	for index, desired := range vm.Publish {
		actual := machine.Publications[index]
		if actual.ListenAddress != "127.0.0.1" || actual.HostPort != desired.HostPort || actual.GuestPort != desired.GuestPort || actual.Protocol != desired.Protocol {
			return fmt.Errorf("machine %q port publications changed; run stack down before recreating it", machine.Name)
		}
	}
	for index, desired := range vm.NICs {
		network := desired.Network
		if network != "default" {
			network = stackNetworkName(network, config.Networks[network])
		}
		actual := machine.NICs[index]
		if actual.NetworkName != network || actual.IP != desired.IP || (desired.MAC != "" && actual.MAC != desired.MAC) {
			return fmt.Errorf("machine %q configuration changed; run stack down before recreating it", machine.Name)
		}
	}
	if vm.Profile != "" && machine.Profile != vm.Profile {
		return fmt.Errorf("machine %q profile changed; run stack down before recreating it", machine.Name)
	}
	if vm.CPUs != 0 && machine.CPUs != vm.CPUs {
		return fmt.Errorf("machine %q CPU count changed; run stack down before recreating it", machine.Name)
	}
	if vm.MemoryMiB != 0 && machine.MemoryMiB != vm.MemoryMiB {
		return fmt.Errorf("machine %q memory changed; run stack down before recreating it", machine.Name)
	}
	var override *domain.ProbeOverride
	if vm.Probes != nil {
		override = vm.Probes.Override
	}
	if !reflect.DeepEqual(machine.ProbeOverride, override) {
		return fmt.Errorf("machine %q probe override changed; run stack down before recreating it", machine.Name)
	}
	if !maps.Equal(machine.Env, resolvedEnv) {
		return fmt.Errorf("machine %q environment changed; run stack down before recreating it", machine.Name)
	}
	return nil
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
			return c.fail(fmt.Errorf("unknown VM %q", name))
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
			return c.fail(fmt.Errorf("machine %q is not owned by stack %q", name, config.Name))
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
			return c.fail(fmt.Errorf("stack has cross-node segments bound to pair %s; remove the pair before stack down", pair.ID))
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
					return c.fail(fmt.Errorf("%v; additionally failed to restore network state: %w", err, rollbackErr))
				}
				return c.fail(err)
			}
		}
		fmt.Fprintln(c.Stdout, removed.ID)
	}
	return 0
}
