// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"sync"
	"text/tabwriter"
	"time"

	"github.com/awrenn/vm/internal/diagnostic"
	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/identifier"
	vmstack "github.com/awrenn/vm/internal/stack"
)

type stackOptions struct {
	file          string
	buildImages   bool
	force         bool
	removeOrphans bool
	checkHealth   bool
	quiet         bool
	checkTimeout  time.Duration
}

func (c *CLI) stack(ctx context.Context, args []string, options stackOptions) int {
	if len(args) == 0 {
		return c.usageFail(&diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "stack command is required", Fields: []diagnostic.Field{{Label: "usage", Value: "vm stack <validate|config|build|up|ps|stop|down> [-f vm.yaml]"}}, Hint: "run 'vm help' to see available commands"})
	}
	command := args[0]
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
	positionals := args[1:]
	if command != "build" && command != "stop" && len(positionals) != 0 {
		return c.usageFail(unexpectedArguments("vm stack "+command, positionals, "vm stack "+command+" [-f vm.yaml]"))
	}
	if command == "ps" && options.quiet && !options.checkHealth {
		return c.usageFail(&diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "option requires another option", Fields: []diagnostic.Field{{Label: "command", Value: "vm stack ps"}, {Label: "option", Value: "--quiet"}, {Label: "required option", Value: "--check"}}})
	}
	if command == "ps" && options.checkTimeout <= 0 {
		return c.usageFail(&diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "timeout must be greater than zero", Fields: []diagnostic.Field{{Label: "command", Value: "vm stack ps"}, {Label: "received timeout", Value: options.checkTimeout.String()}}})
	}
	config, err := vmstack.Load(options.file)
	if err != nil {
		return c.fail(err)
	}
	if (command == "up" && config.Version == vmstack.FormatVersion) || command == "ps" || command == "stop" || command == "down" {
		if err := c.reconcileRuntimeState(ctx); err != nil {
			return c.fail(err)
		}
	}
	switch command {
	case "validate":
		c.printStdoutf("%s is valid\n", config.Source)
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
		return c.stackBuild(ctx, config, positionals)
	case "up":
		return c.stackUp(ctx, config, options.buildImages, options.force)
	case "ps":
		return c.stackPS(ctx, config, options.checkHealth, options.quiet, options.checkTimeout)
	case "stop":
		return c.stackStop(ctx, config, positionals)
	case "down":
		return c.stackDown(ctx, config, options.force, options.removeOrphans)
	}
	return 2
}

func (c *CLI) stackBuild(ctx context.Context, config vmstack.Config, selected []string) int {
	builds := config.ImageBuilds()
	buildTargets := make(map[string]struct{})
	if len(selected) == 0 {
		for tag := range builds {
			buildTargets[tag] = struct{}{}
		}
	} else {
		for _, target := range selected {
			if _, ok := builds[target]; ok {
				buildTargets[target] = struct{}{}
				continue
			}
			if vm, ok := config.VMs[target]; ok {
				if _, declared := builds[vm.Image]; !declared {
					return c.fail(&diagnostic.Error{Code: diagnostic.CodeNotFound, Summary: "stack build target has no declared build", Fields: []diagnostic.Field{{Label: "stack", Value: config.Name}, {Label: "requested target", Value: target}, {Label: "image", Value: vm.Image}}, Hint: "select a VM with an image build or select a buildable image tag"})
				}
				buildTargets[vm.Image] = struct{}{}
				continue
			}
			return c.fail(&diagnostic.Error{Code: diagnostic.CodeNotFound, Summary: "stack build target not found", Fields: []diagnostic.Field{{Label: "stack", Value: config.Name}, {Label: "requested target", Value: target}}, Hint: "select a buildable image tag or VM"})
		}
	}
	for _, tag := range vmstack.SortedKeys(buildTargets) {
		build := builds[tag]
		if code := c.buildImageWithArguments(ctx, tag, build.Path, "", build.Arguments); code != 0 {
			return code
		}
	}
	return 0
}

func (c *CLI) stackUp(ctx context.Context, config vmstack.Config, rebuild, force bool) int {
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
	resolvedImages := make(map[string]domain.Image)
	service := c.stackService()
	var targets vmstack.UpTargets
	if config.Version == vmstack.FormatVersion {
		var err error
		targets, err = service.ResolveUp(ctx, config)
		if err != nil {
			return c.fail(err)
		}
	}
	if config.Version == vmstack.FormatVersionV2 {
		if rebuild {
			if _, err := c.resolveStackImages(ctx, config, false); err != nil {
				return c.fail(err)
			}
			if code := c.stackBuild(ctx, config, nil); code != 0 {
				return code
			}
		}
		var err error
		resolvedImages, err = c.resolveStackImages(ctx, config, true)
		if err != nil {
			return c.fail(err)
		}
		if err := c.reconcileRuntimeState(ctx); err != nil {
			return c.fail(err)
		}
	} else if rebuild {
		if code := c.stackBuild(ctx, config, nil); code != 0 {
			return code
		}
	} else {
		for _, tag := range vmstack.SortedKeys(config.Images) {
			if _, err := c.Store.ResolveImage(ctx, tag); err != nil {
				if !errors.Is(err, identifier.ErrNotFound) {
					return c.fail(err)
				}
				if code := c.stackBuild(ctx, config, []string{tag}); code != 0 {
					return code
				}
			}
		}
	}
	if config.Version == vmstack.FormatVersionV2 {
		var err error
		targets, err = service.ResolveUp(ctx, config)
		if err != nil {
			return c.fail(err)
		}
	}
	request := vmstack.UpRequest{
		Config: config, Machines: make(map[string]vmstack.ResolvedMachine, len(config.VMs)),
		RestartAuthorized: force, ForceRestart: force,
	}
	plannedNetworks := targets.Networks()
	for _, name := range vmstack.SortedKeys(config.VMs) {
		vm := config.VMs[name]
		image, ok := resolvedImages[vm.Image]
		if !ok {
			var err error
			image, err = c.Store.ResolveImage(ctx, vm.Image)
			if err != nil {
				return c.fail(err)
			}
		}
		target, ok := targets.Machine(name)
		if !ok {
			return c.fail(&diagnostic.Error{Code: diagnostic.CodeInternal, Summary: "resolved stack machine target is missing", Fields: []diagnostic.Field{{Label: "stack", Value: config.Name}, {Label: "machine", Value: name}}})
		}
		spec, err := c.resolveStackMachineSpec(
			ctx, config, name, vm, target.ID, &image, resolvedEnvironments[name], plannedNetworks,
		)
		if err != nil {
			return c.fail(err)
		}
		if vm.WaitReady && c.Ready == nil && (spec.Probes == nil || spec.Probes.Readiness == nil) {
			return c.fail(&diagnostic.Error{
				Code: diagnostic.CodeInvalidInput, Summary: "machine cannot wait for a disabled readiness probe",
				Fields: []diagnostic.Field{{Label: "machine", Value: spec.Name}, {Label: "image", Value: spec.Image.Tag}},
				Hint:   "enable the readiness probe or omit '--wait-ready'",
			})
		}
		request.Machines[name] = vmstack.ResolvedMachine{
			Spec: spec, Image: image, WaitReady: vm.WaitReady, ReadyTimeout: vm.ReadyTimeout,
		}
	}
	result, err := service.Up(ctx, config, targets, request)
	var restartRequired *vmstack.GuestRestartRequiredError
	if errors.As(err, &restartRequired) && !force {
		interactive, inspectErr := c.interactive()
		if inspectErr != nil {
			return c.fail(inspectErr)
		}
		if !interactive {
			return c.usageFail(stackRestartConfirmationRequired(config.Name, restartRequired.Machines))
		}
		confirmed, confirmErr := c.confirmStackGuestRestarts(restartRequired.Machines)
		if confirmErr != nil {
			return c.fail(confirmErr)
		}
		if !confirmed {
			return c.fail(&diagnostic.Error{
				Code: diagnostic.CodeConflict, Summary: "stack network reconciliation was cancelled",
				Fields: []diagnostic.Field{{Label: "stack", Value: config.Name}, {Label: "guests requiring restart", Lines: restartRequired.Machines}},
				Hint:   "no stack machine or network state was changed",
			})
		}
		request.RestartAuthorized = true
		result, err = service.Up(ctx, config, targets, request)
	}
	if err != nil {
		return c.fail(err)
	}
	for _, id := range result.ResourceIDs {
		c.printStdout(id)
	}
	return 0
}

func (c *CLI) resolveStackImages(ctx context.Context, config vmstack.Config, includeBuildable bool) (map[string]domain.Image, error) {
	builds := config.ImageBuilds()
	machinesByImage := make(map[string][]string)
	for _, name := range vmstack.SortedKeys(config.VMs) {
		tag := config.VMs[name].Image
		if !includeBuildable {
			if _, buildable := builds[tag]; buildable {
				continue
			}
		}
		machinesByImage[tag] = append(machinesByImage[tag], name)
	}
	resolved := make(map[string]domain.Image, len(machinesByImage))
	var missing []string
	for _, tag := range vmstack.SortedKeys(machinesByImage) {
		image, err := c.Store.ResolveImage(ctx, tag)
		if err == nil {
			resolved[tag] = image
			continue
		}
		if !errors.Is(err, identifier.ErrNotFound) {
			return nil, err
		}
		missing = append(missing, fmt.Sprintf("%s (machines: %s)", tag, strings.Join(machinesByImage[tag], ", ")))
	}
	if len(missing) != 0 {
		return nil, &diagnostic.Error{
			Code: diagnostic.CodeNotFound, Summary: "stack images are unavailable",
			Fields: []diagnostic.Field{{Label: "stack", Value: config.Name}, {Label: "missing images", Lines: missing}},
			Hint:   "run 'vm stack build' or rerun 'vm stack up --build', then retry",
		}
	}
	return resolved, nil
}

func stackRestartConfirmationRequired(stackName string, machines []string) error {
	return &diagnostic.Error{
		Code: diagnostic.CodeInvalidInput, Summary: "stack network changes require guest restart confirmation",
		Fields: []diagnostic.Field{{Label: "stack", Value: stackName}, {Label: "guests requiring restart", Lines: machines}},
		Hint:   "rerun with '--force' to force-stop and restart the listed guests non-interactively",
	}
}

func (c *CLI) confirmStackGuestRestarts(machines []string) (bool, error) {
	if err := c.writeStderr("Stack network changes will stop and restart these guests, discarding their in-memory state:\n"); err != nil {
		return false, err
	}
	for _, machine := range machines {
		if err := c.writeStderr("  %s\n", machine); err != nil {
			return false, err
		}
	}
	if err := c.writeStderr("Continue? [y/N]: "); err != nil {
		return false, err
	}
	line, err := bufio.NewReader(c.Stdin).ReadString('\n')
	if err != nil && (!errors.Is(err, io.EOF) || line == "") {
		return false, inputReadError("read stack guest restart confirmation", err)
	}
	answer := strings.ToLower(strings.TrimSpace(line))
	return answer == "y" || answer == "yes", nil
}

func (c *CLI) warnStackExportDrift(ctx context.Context, config vmstack.Config) error {
	manager := c.networkExportManager()
	if manager == nil {
		return nil
	}
	networks, err := c.Store.ListNetworks(ctx)
	if err != nil {
		return err
	}
	wanted := make(map[string]struct{})
	for localName, networkConfig := range config.Networks {
		wanted[vmstack.NetworkName(localName, networkConfig)] = struct{}{}
	}
	for _, vm := range config.VMs {
		for _, nic := range vm.NICs {
			name := vmstack.NICNetworkName(nic.Network, config.Networks)
			wanted[name] = struct{}{}
		}
	}
	for _, network := range networks {
		if network.Stack == config.Name {
			wanted[network.Name] = struct{}{}
		}
	}
	exports, err := c.Store.ListNetworkExports(ctx)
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
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		observed, observeErr := manager.Observe(ctx, network, export)
		cancel()
		if observeErr != nil {
			return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "network export could not be inspected", Fields: []diagnostic.Field{{Label: "network", Value: network.Name}}, Cause: observeErr}
		}
		if observed == domain.ExportRuntimePresent || observed == domain.ExportRuntimeAttached {
			continue
		}
		c.printStderrf("warning: network %q was exported but its host veth is %s; run `vm network export %s` to repair it\n",
			network.Name, observed, network.Name)
	}
	return nil
}

func (c *CLI) waitStackReady(parent context.Context, target, rawTimeout string) error {
	timeout := 30 * time.Minute
	if rawTimeout != "" {
		parsed, err := time.ParseDuration(rawTimeout)
		if err != nil || parsed <= 0 {
			return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "readiness timeout is invalid", Fields: []diagnostic.Field{{Label: "received timeout", Value: rawTimeout}, {Label: "expected", Value: "a duration greater than zero"}}, Cause: err}
		}
		timeout = parsed
	}
	machine, err := c.Store.Resolve(parent, target)
	if err != nil {
		return err
	}
	if err := c.writeStderr("Waiting for vm %s to be ready...\n", machine.Name); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	if c.Ready != nil {
		return c.Ready.Wait(ctx, machine)
	}
	observation, waitErr := c.Probes.Wait(ctx, machine, "readiness")
	if saveErr := c.saveObservation(parent, machine.ID, observation); saveErr != nil {
		return saveErr
	}
	return waitErr
}

func (c *CLI) stackPS(ctx context.Context, config vmstack.Config, checkHealth, quiet bool, timeout time.Duration) int {
	machines, err := c.Store.List(ctx)
	if err != nil {
		return c.fail(err)
	}
	machines = stackMachines(config.Name, machines)
	if checkHealth {
		return c.stackPSCheck(ctx, machines, quiet, timeout)
	}
	w := tabwriter.NewWriter(c.Stdout, 0, 4, 2, ' ', 0)
	c.printTable(w, "NAME\tSTATE\tIMAGE\tNETWORKS")
	for _, machine := range machines {
		c.printTablef(w, "%s\t%s\t%s\t%s\n", machine.Name, machine.State, machine.Image, machineNetworks(machine))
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

func (c *CLI) stackPSCheck(ctx context.Context, machines []domain.Machine, quiet bool, timeout time.Duration) int {
	ctx, cancel := context.WithTimeout(ctx, timeout)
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
			c.printStdoutf("%s\t%s\n", result.machine.Name, result.status)
			failed = failed || result.status != string(domain.ProbeHealthy)
		}
	} else {
		w := tabwriter.NewWriter(c.Stdout, 0, 4, 2, ' ', 0)
		c.printTable(w, "NAME\tSTATE\tHEALTH\tIMAGE\tNETWORKS\tDETAIL")
		for _, result := range results {
			c.printTablef(w, "%s\t%s\t%s\t%s\t%s\t%s\n",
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
	observation, checkErr := c.Probes.Check(ctx, machine, "health")
	result.status = string(observation.Status)
	result.detail = observation.Detail
	result.err = checkErr
	if err := c.saveObservation(context.WithoutCancel(ctx), machine.ID, observation); err != nil {
		if result.err == nil {
			result.err = err
		} else {
			result.err = diagnostic.WithRelated(result.err, err)
		}
	}
	return result
}

func oneLine(value string) string {
	return strings.NewReplacer("\r", " ", "\n", " ", "\t", " ").Replace(value)
}

func (c *CLI) stackStop(ctx context.Context, config vmstack.Config, selected []string) int {
	service := c.stackService()
	result, err := service.Stop(ctx, config, selected)
	if err != nil {
		return c.fail(err)
	}
	for _, id := range result.ResourceIDs {
		c.printStdout(id)
	}
	return 0
}

func (c *CLI) stackDown(ctx context.Context, config vmstack.Config, force, removeOrphans bool) int {
	service := c.stackService()
	result, err := service.Down(ctx, config, vmstack.DownOptions{
		Force: force, RemoveOrphans: removeOrphans, Source: config.Source,
	})
	if err != nil {
		return c.fail(err)
	}
	for _, id := range result.ResourceIDs {
		c.printStdout(id)
	}
	c.printStackOrphanWarning(config, result)
	return 0
}

func (c *CLI) printStackOrphanWarning(config vmstack.Config, result vmstack.Result) {
	if len(result.OrphanMachines) == 0 && len(result.OrphanNetworks) == 0 {
		return
	}
	c.printStderr("warning: stack has retained orphan resources")
	c.printStderrf("  stack: %s\n  source: %s\n", config.Name, config.Source)
	if len(result.OrphanMachines) != 0 {
		c.printStderrf("  machines: %s\n", strings.Join(result.OrphanMachines, ", "))
	}
	if len(result.OrphanNetworks) != 0 {
		c.printStderrf("  networks: %s\n", strings.Join(result.OrphanNetworks, ", "))
	}
	c.printStderr("  hint: rerun with '--remove-orphans' to delete them")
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
