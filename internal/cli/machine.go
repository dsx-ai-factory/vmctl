// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/awrenn/vm/internal/app"
	vmbackend "github.com/awrenn/vm/internal/backend"
	toolssh "github.com/awrenn/vm/internal/clients/ssh"
	"github.com/awrenn/vm/internal/diagnostic"
	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/identifier"
	"github.com/awrenn/vm/internal/identity"
	"github.com/awrenn/vm/internal/lifecycle"
	"github.com/awrenn/vm/internal/machinespec"
	vmnetwork "github.com/awrenn/vm/internal/network"
	vmprobe "github.com/awrenn/vm/internal/probe"
	vmshell "github.com/awrenn/vm/internal/shell"
	"github.com/awrenn/vm/internal/state"
	"github.com/awrenn/vm/internal/vsock"
)

type runOptions struct {
	name           string
	networks       []string
	ips            []string
	macs           []string
	publications   []string
	allowEgress    bool
	probesFile     string
	waitReady      bool
	readyTimeout   time.Duration
	attach         bool
	arch           string
	cpus           int
	memory         int
	maxNICSlots    int
	maxNICSlotsSet bool
}

func (c *CLI) run(ctx context.Context, args []string, options runOptions) int {
	if options.name == "" || len(args) != 1 {
		if options.name == "" {
			return c.usageFail(&diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "machine name is required", Fields: []diagnostic.Field{{Label: "command", Value: "vm run"}, {Label: "expected option", Value: "--name <name>"}}})
		}
		return c.usageFail(&diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "image is required", Fields: []diagnostic.Field{{Label: "command", Value: "vm run"}, {Label: "usage", Value: "vm run --name <name> [options] <image>"}, {Label: "expected", Value: "one image argument"}}})
	}
	if options.attach {
		return c.usageFail(&diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "attached mode is not supported", Fields: []diagnostic.Field{{Label: "option", Value: "--attach"}}, Hint: "omit '--attach' to start the machine in detached mode"})
	}
	if options.readyTimeout <= 0 {
		return c.usageFail(&diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "readiness timeout must be positive", Fields: []diagnostic.Field{
			{Label: "option", Value: "--ready-timeout"}, {Label: "received value", Value: options.readyTimeout.String()}, {Label: "expected", Value: "a duration greater than zero"},
		}})
	}
	image, err := c.Store.ResolveImage(ctx, args[0])
	if err != nil {
		return c.fail(err)
	}
	if err := c.reconcileRuntimeState(ctx); err != nil {
		return c.fail(err)
	}
	var probeOverride *domain.ProbeOverride
	if options.probesFile != "" {
		probeOverride, err = vmprobe.ReadOverride(options.probesFile)
		if err != nil {
			return c.fail(err)
		}
	}
	effectiveProbes := vmprobe.Resolve(image.Probes, probeOverride)
	if options.waitReady && c.Ready == nil && (effectiveProbes == nil || effectiveProbes.Readiness == nil) {
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "machine cannot wait for a disabled readiness probe", Fields: []diagnostic.Field{{Label: "machine", Value: options.name}, {Label: "image", Value: image.Tag}}, Hint: "enable the readiness probe or omit '--wait-ready'"})
	}
	id, err := identifier.New()
	if err != nil {
		return c.fail(err)
	}
	operationCtx, operationCancel := context.WithTimeout(ctx, 2*time.Minute)
	defer operationCancel()
	nics, err := buildMachineNICs(operationCtx, c.Store, id, options.name, options.networks, options.ips, options.macs)
	if err != nil {
		return c.fail(err)
	}
	parsedPublications, err := parseRunPublications(options.publications)
	if err != nil {
		return c.fail(err)
	}
	resolved, err := machinespec.Resolve(machinespec.Input{
		ID: id, Name: options.name, Source: machinespec.SourceCommand, VsockCID: vsock.CIDForID(id),
		HostArchitecture: c.HostArchitecture,
		Image:            &image, ImageSource: machinespec.SourceCommand,
		NICs: nics, Publications: parsedPublications,
		Overrides: machinespec.Overrides{
			Arch: options.arch, CPUs: options.cpus, MemoryMiB: options.memory, MaxNICSlots: options.maxNICSlots, MaxNICSlotsSet: options.maxNICSlotsSet, AllowEgress: options.allowEgress,
			ProbeOverride: probeOverride, Source: machinespec.SourceCommand,
		},
	})
	if err != nil {
		return c.fail(err)
	}
	machine := machineFromResolvedSpec(resolved, time.Now().UTC())
	service := c.machineService()
	request := lifecycle.CreationRequest{
		Machine: machine, Image: &image, Start: true,
		StartOptions: vmbackend.StartOptions{WaitForCloudInit: options.waitReady},
	}
	running, err := service.Create(operationCtx, request)
	if err != nil {
		return c.fail(err)
	}
	operationCancel()
	if options.waitReady {
		if err := c.writeStderr("Waiting for vm %s to be ready...\n", running.Name); err != nil {
			return c.fail(err)
		}
		readyCtx, readyCancel := context.WithTimeout(ctx, options.readyTimeout)
		defer readyCancel()
		if c.Ready != nil {
			if err := c.Ready.Wait(readyCtx, running); err != nil {
				return c.fail(err)
			}
		} else {
			observation, waitErr := c.Probes.Wait(readyCtx, running, "readiness")
			if saveErr := c.saveObservation(ctx, running.ID, observation); saveErr != nil {
				return c.fail(saveErr)
			}
			if waitErr != nil {
				return c.fail(waitErr)
			}
		}
	}
	c.printStdout(running.ID)
	return 0
}

func (c *CLI) shell(ctx context.Context, args []string) int {
	if len(args) < 1 || (len(args) > 1 && (args[1] != "--" || len(args) == 2)) {
		return c.usageFail(requiredInput("machine", "vm shell", "vm shell <machine> [-- <command> [args...]]"))
	}
	if err := c.reconcileRuntimeState(ctx); err != nil {
		return c.fail(err)
	}
	machine, err := c.Store.Resolve(ctx, args[0])
	if err != nil {
		return c.fail(err)
	}
	if machine.State != domain.MachineRunning {
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "machine shell is unavailable", Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "current state", Value: string(machine.State)}, {Label: "required state", Value: "running"}}, Hint: fmt.Sprintf("run 'vm start %s' first", machine.Name)})
	}
	sshIdentity, err := identity.Ensure(ctx, filepath.Join(c.Store.Dir(), "ssh"))
	if err != nil {
		return c.fail(err)
	}
	executable, err := os.Executable()
	if err != nil {
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "vm executable path could not be determined", Hint: "retry using the repository-built vm executable", Cause: err})
	}
	client := vmshell.Client{
		VMExecutable: executable,
		Identity:     sshIdentity, SSH: c.ShellSSH,
	}
	var remoteCommand []string
	if len(args) > 1 {
		remoteCommand = args[2:]
	}
	if err := client.Open(ctx, machine, remoteCommand); err != nil {
		var exitErr *toolssh.ExitError
		if errors.As(err, &exitErr) {
			code := exitErr.ExitCode()
			if code > 0 {
				return code
			}
		}
		return c.fail(err)
	}
	return 0
}

func (c *CLI) logs(ctx context.Context, args []string, follow bool) int {
	if len(args) != 1 {
		return c.usageFail(requiredInput("machine", "vm logs", "vm logs [--follow] <machine>"))
	}
	machine, err := c.Store.Resolve(ctx, args[0])
	if err != nil {
		return c.fail(err)
	}
	if c.Console == nil {
		return c.fail(&diagnostic.Error{
			Code: diagnostic.CodeUnavailable, Summary: "machine serial console is unavailable",
			Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}},
			Hint:   "use a QEMU backend that records the machine serial console",
		})
	}
	console, err := c.Console.OpenConsole(machine)
	if err != nil {
		return c.fail(err)
	}
	if err := streamConsole(ctx, console, c.Stdout, follow); err != nil {
		return c.fail(&diagnostic.Error{
			Code: diagnostic.CodeUnavailable, Summary: "machine serial console could not be read",
			Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}}, Cause: err,
		})
	}
	return 0
}

func streamConsole(ctx context.Context, console io.ReadCloser, output io.Writer, follow bool) (returnErr error) {
	defer func() {
		if closeErr := console.Close(); closeErr != nil {
			if returnErr == nil {
				returnErr = closeErr
			} else {
				returnErr = diagnostic.WithRelated(returnErr, closeErr)
			}
		}
	}()
	buffer := make([]byte, 32*1024)
	for {
		count, readErr := console.Read(buffer)
		if count > 0 {
			written, writeErr := output.Write(buffer[:count])
			if writeErr == nil && written != count {
				writeErr = io.ErrShortWrite
			}
			if writeErr != nil {
				return outputWriteError("standard output", writeErr)
			}
		}
		if errors.Is(readErr, io.EOF) {
			if !follow {
				return nil
			}
			timer := time.NewTimer(100 * time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil
			case <-timer.C:
				continue
			}
		}
		if readErr != nil {
			return readErr
		}
	}
}

type healthOptions struct {
	wait    bool
	timeout time.Duration
	quiet   bool
}

func (c *CLI) health(ctx context.Context, args []string, options healthOptions) int {
	if len(args) == 0 {
		return c.usageFail(requiredInput("machine", "vm health", "vm health [--wait] [--timeout <duration>] [-q] <machine> [machine...]"))
	}
	if options.timeout <= 0 {
		return c.usageFail(&diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "timeout must be greater than zero", Fields: []diagnostic.Field{{Label: "command", Value: "vm health"}, {Label: "received timeout", Value: options.timeout.String()}}})
	}
	if err := c.reconcileRuntimeState(ctx); err != nil {
		return c.fail(err)
	}
	failed := false
	for _, target := range args {
		machine, err := c.Store.Resolve(ctx, target)
		if err != nil {
			c.printError(err)
			failed = true
			continue
		}
		var status, detail string
		if machine.State != domain.MachineRunning {
			status, detail, failed = string(machine.State), "QEMU is not running", true
		} else if machine.Probes == nil || machine.Probes.Health == nil {
			status, detail, failed = string(domain.ProbeUnknown), "no health probe registered", true
		} else if c.Probes == nil {
			status, detail, failed = string(domain.ProbeUnavailable), "probe runner is unavailable", true
		} else {
			probeCtx, cancel := context.WithTimeout(ctx, options.timeout)
			var observation domain.ProbeObservation
			if options.wait {
				if err := c.writeStderr("Waiting for vm %s to be healthy...\n", machine.Name); err != nil {
					cancel()
					return c.fail(err)
				}
				observation, err = c.Probes.Wait(probeCtx, machine, "health")
			} else {
				observation, err = c.Probes.Check(probeCtx, machine, "health")
			}
			cancel()
			if saveErr := c.saveObservation(ctx, machine.ID, observation); saveErr != nil {
				if err != nil {
					return c.fail(diagnostic.WithRelated(err, saveErr))
				}
				return c.fail(saveErr)
			}
			if err != nil {
				return c.fail(err)
			}
			status, detail = string(observation.Status), observation.Detail
			if observation.Status != domain.ProbeHealthy {
				failed = true
			}
		}
		if options.quiet {
			c.printStdoutf("%s\t%s\n", machine.Name, status)
		} else {
			c.printStdoutf("%s\t%s\t%s\n", machine.Name, status, detail)
		}
	}
	if failed {
		return 1
	}
	return 0
}

func (c *CLI) inspect(ctx context.Context, args []string) int {
	if len(args) != 1 {
		return c.usageFail(requiredInput("machine", "vm inspect", "vm inspect <machine>"))
	}
	if err := c.reconcileRuntimeState(ctx); err != nil {
		return c.fail(err)
	}
	machine, err := c.Store.Resolve(ctx, args[0])
	if err != nil {
		return c.fail(err)
	}
	encoder := json.NewEncoder(c.Stdout)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(machine); err != nil {
		return c.fail(err)
	}
	return 0
}

func (c *CLI) saveObservation(ctx context.Context, target string, observation domain.ProbeObservation) error {
	_, err := c.Store.Update(ctx, target, func(machine *domain.Machine) error {
		if machine.Runtime == nil || observation.BootID != machine.Runtime.BootID {
			return &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "probe result is stale", Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "probe", Value: observation.Kind}, {Label: "reason", Value: "machine runtime changed during the probe"}}, Hint: "run the probe again"}
		}
		copy := observation
		copy.Detail = vmprobe.BoundDetail(copy.Detail)
		if observation.Kind == "health" {
			machine.HealthObservation = &copy
		} else {
			machine.ReadinessObservation = &copy
		}
		return nil
	})
	return err
}

func (c *CLI) vsockConnect(ctx context.Context, args []string) (exitCode int) {
	if len(args) != 2 {
		return 2
	}
	cid, err := strconv.ParseUint(args[0], 10, 32)
	if err != nil {
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "vsock endpoint is invalid", Fields: []diagnostic.Field{{Label: "field", Value: "CID"}}, Cause: err})
	}
	port, err := strconv.ParseUint(args[1], 10, 32)
	if err != nil {
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "vsock endpoint is invalid", Fields: []diagnostic.Field{{Label: "field", Value: "port"}}, Cause: err})
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	conn, err := c.Dialer.DialContext(ctx, uint32(cid), uint32(port))
	if err != nil {
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "vsock endpoint could not be connected", Fields: []diagnostic.Field{{Label: "CID", Value: args[0]}, {Label: "port", Value: args[1]}}, Cause: err})
	}
	defer func() {
		if closeErr := conn.Close(); closeErr != nil && exitCode == 0 {
			exitCode = c.fail(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "vsock connection could not be closed", Fields: []diagnostic.Field{{Label: "CID", Value: args[0]}, {Label: "port", Value: args[1]}}, Cause: closeErr})
		}
	}()
	writeDone := make(chan error, 1)
	go func() {
		_, err := io.Copy(conn, c.Stdin)
		writeDone <- err
	}()
	if _, err := io.Copy(c.Stdout, conn); err != nil {
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "vsock stream failed", Fields: []diagnostic.Field{{Label: "direction", Value: "guest to standard output"}}, Cause: err})
	}
	select {
	case err := <-writeDone:
		if err != nil {
			return c.fail(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "vsock stream failed", Fields: []diagnostic.Field{{Label: "direction", Value: "standard input to guest"}}, Cause: err})
		}
	default:
	}
	return 0
}

func (c *CLI) lifecycle(ctx context.Context, command string, args []string) int {
	if len(args) != 1 {
		return c.usageFail(requiredInput("machine", "vm "+command, "vm "+command+" <machine>"))
	}
	service := c.machineApplicationService()
	var response app.MachineResponse
	var err error
	switch command {
	case "start":
		if service.Start == nil {
			return c.fail(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "machine start capability is unavailable"})
		}
		response, err = service.Start(ctx, app.StartMachineRequest{Target: args[0]})
	case "stop":
		response, err = callMachineStateCapability(ctx, service.Stop, command, args[0])
	case "kill":
		response, err = callMachineStateCapability(ctx, service.Kill, command, args[0])
	case "freeze":
		response, err = callMachineStateCapability(ctx, service.Freeze, command, args[0])
	case "unfreeze":
		response, err = callMachineStateCapability(ctx, service.Unfreeze, command, args[0])
	}
	if err != nil {
		return c.fail(err)
	}
	c.printStdoutf("%s\n", response.Machine.ID)
	return 0
}

func callMachineStateCapability(ctx context.Context, capability app.ChangeMachineState, operation, target string) (app.MachineResponse, error) {
	if capability == nil {
		return app.MachineResponse{}, &diagnostic.Error{
			Code: diagnostic.CodeUnavailable, Summary: "machine state capability is unavailable",
			Fields: []diagnostic.Field{{Label: "operation", Value: operation}},
		}
	}
	return capability(ctx, app.MachineTargetRequest{Target: target})
}

func (c *CLI) restart(ctx context.Context, args []string, force bool) int {
	if len(args) != 1 {
		return c.usageFail(requiredInput("machine", "vm restart", "vm restart [--force] <machine>"))
	}
	service := c.machineApplicationService()
	if service.Restart == nil {
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "machine restart capability is unavailable"})
	}
	response, err := service.Restart(ctx, app.RestartMachineRequest{Target: args[0], Force: force})
	if err != nil {
		return c.fail(err)
	}
	c.printStdoutf("%s\n", response.Machine.ID)
	return 0
}

func (c *CLI) machineService() lifecycle.MachineService {
	return lifecycle.NewMachineService(c.Store, c.Disk, c.Backend, c.Network)
}

type createOptions struct {
	name        string
	networks    []string
	ips         []string
	macs        []string
	image       string
	arch        string
	cpus        int
	memory      int
	allowEgress bool
	probesFile  string
}

func (c *CLI) create(ctx context.Context, args []string, options createOptions) int {
	if options.name == "" || len(args) != 0 {
		if options.name == "" {
			return c.usageFail(&diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "machine name is required", Fields: []diagnostic.Field{{Label: "command", Value: "vm create"}, {Label: "expected option", Value: "--name <name>"}, {Label: "usage", Value: "vm create --name <name> [--image <image>]"}}})
		}
		return c.usageFail(unexpectedArguments("vm create", args, "vm create --name <name> [--image <image>]"))
	}
	var probeOverride *domain.ProbeOverride
	if options.probesFile != "" {
		var err error
		probeOverride, err = vmprobe.ReadOverride(options.probesFile)
		if err != nil {
			return c.fail(err)
		}
	}
	service := c.machineApplicationService()
	if service.Create == nil {
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "machine creation capability is unavailable"})
	}
	response, err := service.Create(ctx, app.CreateMachineRequest{
		Name: options.name, Image: options.image, Architecture: options.arch,
		CPUs: options.cpus, MemoryMiB: options.memory, AllowEgress: options.allowEgress,
		Networks: options.networks, NetworkIPs: machineNetworkValues(options.ips), NetworkMACs: machineNetworkValues(options.macs),
		ProbeOverride: probeOverride,
	})
	if err != nil {
		return c.fail(err)
	}
	c.printStdout(response.Machine.ID)
	return 0
}

func (c *CLI) machineApplicationService() app.MachineService {
	if c.useRuntimeFactory {
		return c.application.Machines
	}
	resourceService := c.machineService()
	var reconcile app.ReconcileRuntime
	if c.Reconciler != nil {
		reconcile = c.Reconciler.Reconcile
	}
	return app.NewMachineService(app.MachineServiceConfig{
		ResolveImage: c.Store.ResolveImage,
		ResolveNetwork: func(ctx context.Context, name string) (domain.Network, error) {
			return vmnetwork.Resolve(ctx, c.Store, name)
		},
		CreateResolved: resourceService.Create, ListResolved: c.Store.List,
		CloneResolved: resourceService.Clone, StartResolved: resourceService.Start,
		StopResolved: resourceService.Stop, RestartResolved: resourceService.Restart,
		KillResolved: resourceService.Kill, FreezeResolved: resourceService.Freeze,
		UnfreezeResolved: resourceService.Unfreeze, DestroyResolved: resourceService.Destroy,
		Reconcile:        reconcile,
		HostArchitecture: c.HostArchitecture,
	})
}

func machineNetworkValues(values []string) []app.MachineNetworkValue {
	result := make([]app.MachineNetworkValue, 0, len(values))
	for _, raw := range values {
		networkName, value, qualified := strings.Cut(raw, ":")
		if !qualified {
			networkName, value = "", raw
		}
		result = append(result, app.MachineNetworkValue{Network: networkName, Value: value})
	}
	return result
}

func requestedMAC(raw, id string) (string, error) {
	if raw == "" {
		return vmnetwork.MACForID(id), nil
	}
	mac, err := net.ParseMAC(raw)
	if err != nil || len(mac) != 6 {
		return "", &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "MAC address is invalid", Fields: []diagnostic.Field{{Label: "option", Value: "--mac"}, {Label: "received value", Value: raw}, {Label: "expected format", Value: "a unicast 48-bit MAC address"}}, Cause: err}
	}
	if mac[0]&1 != 0 {
		return "", &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "MAC address is multicast", Fields: []diagnostic.Field{{Label: "received value", Value: raw}, {Label: "expected", Value: "a unicast MAC address"}}}
	}
	return mac.String(), nil
}

func invalidIP(value string, cause error) error {
	return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "IP address is invalid", Fields: []diagnostic.Field{{Label: "option", Value: "--ip"}, {Label: "received value", Value: value}, {Label: "expected format", Value: "<network>:<CIDR>"}}, Cause: cause}
}

func buildMachineNICs(ctx context.Context, store *state.Store, machineID, machineName string, networkNames, ips, macs []string) ([]domain.MachineNIC, error) {
	if len(networkNames) == 0 {
		networkNames = []string{"default"}
	}
	nics := make([]domain.MachineNIC, 0, len(networkNames))
	byName := make(map[string]int, len(networkNames))
	for _, requestedName := range networkNames {
		if _, duplicate := byName[requestedName]; duplicate {
			return nil, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "network is attached more than once", Fields: []diagnostic.Field{{Label: "machine", Value: machineName}, {Label: "network", Value: requestedName}}, Hint: "specify each network only once"}
		}
		network, err := vmnetwork.Resolve(ctx, store, requestedName)
		if err != nil {
			return nil, err
		}
		byName[requestedName] = len(nics)
		nics = append(nics, domain.MachineNIC{
			NetworkID: network.ID, NetworkName: network.Name,
			MAC: vmnetwork.MACForAttachment(machineID, network.ID),
		})
	}
	for _, raw := range ips {
		index, value, err := attachmentValue(raw, networkNames, byName, "IP")
		if err != nil {
			return nil, err
		}
		if nics[index].IP != "" {
			return nil, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "network has more than one IP address", Fields: []diagnostic.Field{{Label: "network", Value: networkNames[index]}, {Label: "received IPs", Value: nics[index].IP + ", " + value}}, Hint: "specify at most one --ip value for each network"}
		}
		prefix, err := netip.ParsePrefix(value)
		if err != nil {
			return nil, invalidIP(raw, err)
		}
		nics[index].IP = prefix.String()
	}
	configuredMAC := make(map[int]bool, len(macs))
	for _, raw := range macs {
		index, value, err := attachmentValue(raw, networkNames, byName, "MAC")
		if err != nil {
			return nil, err
		}
		if configuredMAC[index] {
			return nil, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "network has more than one MAC address", Fields: []diagnostic.Field{{Label: "network", Value: networkNames[index]}}, Hint: "specify at most one --mac value for each network"}
		}
		nics[index].MAC, err = requestedMAC(value, machineID)
		if err != nil {
			return nil, err
		}
		configuredMAC[index] = true
	}
	return nics, nil
}

func attachmentValue(raw string, networkNames []string, byName map[string]int, kind string) (int, string, error) {
	for _, name := range networkNames {
		if value, found := strings.CutPrefix(raw, name+":"); found {
			if value == "" {
				return 0, "", &diagnostic.Error{
					Code: diagnostic.CodeInvalidInput, Summary: kind + " value is required",
					Fields: []diagnostic.Field{{Label: "network", Value: name}, {Label: "received value", Value: raw}},
					Hint:   fmt.Sprintf("provide a value after '%s:'", name),
				}
			}
			return byName[name], value, nil
		}
	}
	if kind == "IP" {
		return 0, "", &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "IP address does not identify a network", Fields: []diagnostic.Field{{Label: "received IP", Value: raw}, {Label: "attached networks", Value: strings.Join(networkNames, ", ")}}, Hint: "use '--ip <network>:<CIDR>'"}
	}
	return 0, "", &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: kind + " does not identify a network", Fields: []diagnostic.Field{{Label: "received value", Value: raw}, {Label: "attached networks", Value: strings.Join(networkNames, ", ")}}, Hint: fmt.Sprintf("use '--%s <network>:%s'", strings.ToLower(kind), strings.ToLower(kind))}
}
