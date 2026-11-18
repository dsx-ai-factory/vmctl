// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/NVIDIA/vmctl/internal/app"
	toolssh "github.com/NVIDIA/vmctl/internal/clients/ssh"
	"github.com/NVIDIA/vmctl/internal/diagnostic"
	"github.com/NVIDIA/vmctl/internal/domain"
	vmprobe "github.com/NVIDIA/vmctl/internal/probe"
)

type runOptions struct {
	name         string
	networks     []string
	ips          []string
	macs         []string
	publications []string
	allowEgress  bool
	probesFile   string
	waitReady    bool
	readyTimeout time.Duration
	attach       bool
	arch         string
	cpus         int
	memory       int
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
	var probeOverride *domain.ProbeOverride
	var err error
	if options.probesFile != "" {
		probeOverride, err = vmprobe.ReadOverride(options.probesFile)
		if err != nil {
			return c.fail(err)
		}
	}
	parsedPublications, err := parseRunPublications(options.publications)
	if err != nil {
		return c.fail(err)
	}
	service := c.machineApplicationService()
	if service.Run == nil {
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "machine run service is unavailable"})
	}
	response, err := service.Run(ctx, app.RunMachineRequest{
		Name: options.name, Image: args[0], Architecture: options.arch,
		CPUs: options.cpus, MemoryMiB: options.memory,
		AllowEgress: options.allowEgress,
		Networks:    options.networks, NetworkIPs: machineNetworkValues(options.ips), NetworkMACs: machineNetworkValues(options.macs),
		Publications: parsedPublications, ProbeOverride: probeOverride,
		WaitReady: options.waitReady, ReadinessTimeout: options.readyTimeout,
	})
	if err != nil {
		return c.fail(err)
	}
	c.printStdout(response.Machine.ID)
	return 0
}

func (c *CLI) shell(ctx context.Context, args []string) int {
	if len(args) < 1 || (len(args) > 1 && (args[1] != "--" || len(args) == 2)) {
		return c.usageFail(requiredInput("machine", "vm shell", "vm shell <machine> [-- <command> [args...]]"))
	}
	var remoteCommand []string
	if len(args) > 1 {
		remoteCommand = args[2:]
	}
	service := c.machineApplicationService()
	if service.Shell == nil {
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "machine shell capability is unavailable"})
	}
	response, err := service.Shell(ctx, app.MachineShellRequest{Target: args[0], RemoteCommand: remoteCommand})
	if err != nil {
		return c.fail(err)
	}
	if err := response.Session(ctx, c.Stdin, c.Stdout, c.Stderr); err != nil {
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
	service := c.machineApplicationService()
	if service.Logs == nil {
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "machine logs capability is unavailable"})
	}
	response, err := service.Logs(ctx, app.MachineTargetRequest{Target: args[0]})
	if err != nil {
		return c.fail(err)
	}
	if err := streamConsole(ctx, response.Console, c.Stdout, follow); err != nil {
		return c.fail(&diagnostic.Error{
			Code: diagnostic.CodeUnavailable, Summary: "machine serial console could not be read",
			Fields: []diagnostic.Field{{Label: "machine", Value: response.Machine.Name}}, Cause: err,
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
		if ctx.Err() != nil {
			return nil
		}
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
	service := c.machineApplicationService()
	if service.Health == nil {
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "machine health capability is unavailable"})
	}
	response, operationErr := service.Health(ctx, app.HealthMachinesRequest{Targets: args, Wait: options.wait, Timeout: options.timeout})
	for _, result := range response.Results {
		if result.Err != nil {
			c.printError(result.Err)
			continue
		}
		if options.quiet {
			c.printStdoutf("%s\t%s\n", result.Machine.Name, result.Status)
		} else {
			c.printStdoutf("%s\t%s\t%s\n", result.Machine.Name, result.Status, result.Detail)
		}
	}
	if operationErr != nil {
		return c.fail(operationErr)
	}
	if response.Failed {
		return 1
	}
	return 0
}

func (c *CLI) inspect(ctx context.Context, args []string) int {
	if len(args) != 1 {
		return c.usageFail(requiredInput("machine", "vm inspect", "vm inspect <machine>"))
	}
	service := c.machineApplicationService()
	if service.Inspect == nil {
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "machine inspect capability is unavailable"})
	}
	response, err := service.Inspect(ctx, app.MachineTargetRequest{Target: args[0]})
	if err != nil {
		return c.fail(err)
	}
	encoder := json.NewEncoder(c.Stdout)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(response.Machine); err != nil {
		return c.fail(err)
	}
	return 0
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
	service := c.vsockApplicationService()
	if service.Connect == nil {
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "vsock connection capability is unavailable"})
	}
	_, err = service.Connect(ctx, app.ConnectVsockRequest{
		CID: uint32(cid), Port: uint32(port), CIDLabel: args[0], PortLabel: args[1], Input: c.Stdin, Output: c.Stdout,
	})
	if err != nil {
		return c.fail(err)
	}
	return exitCode
}

func (c *CLI) vsockApplicationService() app.VsockService {
	return c.application.Vsock
}

func (c *CLI) lifecycle(ctx context.Context, command string, args []string, accelerator string) int {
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
		response, err = service.Start(ctx, app.StartMachineRequest{Target: args[0], Accelerator: accelerator})
	case "stop":
		response, err = callMachineStateCapability(ctx, service.Stop, command, args[0])
	case "kill":
		response, err = callMachineStateCapability(ctx, service.Kill, command, args[0])
	case "pause":
		response, err = callMachineStateCapability(ctx, service.Freeze, command, args[0])
	case "unpause":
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
	return c.application.Machines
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

func (c *CLI) setMachineType(ctx context.Context, args []string) int {
	if len(args) != 2 {
		return c.usageFail(requiredInput("machine and type", "vm machine-type", "vm machine-type <machine> <type>"))
	}
	service := c.machineApplicationService()
	if service.SetMachineType == nil {
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "machine type selection is unavailable"})
	}
	machine, err := service.SetMachineType(ctx, args[0], args[1])
	if err != nil {
		return c.fail(err)
	}
	c.printStdoutf("%s\n", machine.MachineType)
	return 0
}
