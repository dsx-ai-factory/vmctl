// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"errors"
	"fmt"
	"time"

	vmbackend "github.com/awrenn/vm/internal/backend"
	"github.com/awrenn/vm/internal/diagnostic"
	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/lifecycle"
	vmnetwork "github.com/awrenn/vm/internal/network"
	vmstack "github.com/awrenn/vm/internal/stack"
)

type stackRuntime struct {
	cli           *CLI
	pendingStarts map[string]context.CancelFunc
}

func (c *CLI) stackService() vmstack.StackService {
	return vmstack.NewStackService(c.Store, &stackRuntime{cli: c, pendingStarts: make(map[string]context.CancelFunc)})
}

func (r *stackRuntime) CreateNetwork(ctx context.Context, network domain.Network) error {
	_, err := r.cli.networkService().Create(ctx, vmnetwork.CreationRequest{
		ID: network.ID, Name: network.Name, Bridge: network.Bridge, MTU: network.MTU,
		Stack: network.Stack, CreatedAt: network.CreatedAt,
	})
	return err
}

func (r *stackRuntime) CreateMachine(ctx context.Context, resolved vmstack.ResolvedMachine) (domain.Machine, error) {
	machine := machineFromResolvedSpec(resolved.Spec, time.Now().UTC())
	image := resolved.Image
	request := lifecycle.CreationRequest{
		Machine: machine, Image: &image, Start: false,
		StartOptions: vmbackend.StartOptions{WaitForCloudInit: resolved.WaitReady},
	}
	service := r.cli.machineService()
	opCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	created, err := service.Create(opCtx, request)
	if err != nil {
		return domain.Machine{}, err
	}
	return created, nil
}

func (r *stackRuntime) ConfigurePowerBinding(ctx context.Context, bmcMachineID, targetMachineID string) error {
	return r.cli.Store.ConfigurePowerBinding(ctx, bmcMachineID, targetMachineID, time.Now().UTC())
}

func (r *stackRuntime) AttachMachineNetwork(ctx context.Context, target, stack string, nic domain.MachineNIC) (domain.Machine, error) {
	opCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return r.cli.machineService().AttachStackNetwork(opCtx, target, stack, nic)
}

func (r *stackRuntime) UpdateMachineNetworks(ctx context.Context, target, stack string, expected, desired []domain.MachineNIC) (domain.Machine, error) {
	opCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	return r.cli.machineService().UpdateStackNetworks(opCtx, target, stack, expected, desired)
}

func (r *stackRuntime) StartMachine(ctx context.Context, target string, waitForCloudInit bool) (domain.Machine, error) {
	opCtx, cancel := context.WithCancel(ctx)
	timer := time.AfterFunc(15*time.Second, cancel)
	running, err := r.cli.machineService().Start(opCtx, target, vmbackend.StartOptions{WaitForCloudInit: waitForCloudInit})
	timer.Stop()
	if err != nil {
		cancel()
		return domain.Machine{}, err
	}
	r.retainStartContext(running.ID, waitForCloudInit, cancel)
	return running, nil
}

func (r *stackRuntime) retainStartContext(target string, waitReady bool, cancel context.CancelFunc) {
	if !waitReady {
		cancel()
		return
	}
	if previous := r.pendingStarts[target]; previous != nil {
		previous()
	}
	r.pendingStarts[target] = cancel
}

func (r *stackRuntime) releaseStartContext(target string) {
	if cancel := r.pendingStarts[target]; cancel != nil {
		delete(r.pendingStarts, target)
		cancel()
	}
}

func (r *stackRuntime) WaitMachineReady(ctx context.Context, target, timeout string) error {
	defer r.releaseStartContext(target)
	return r.cli.waitStackReady(ctx, target, timeout)
}

func (r *stackRuntime) StopMachine(ctx context.Context, target string) (domain.Machine, error) {
	opCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	return r.cli.machineService().Stop(opCtx, target)
}

func (r *stackRuntime) KillMachine(ctx context.Context, target string) (domain.Machine, error) {
	opCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	return r.cli.machineService().Kill(opCtx, target)
}

func (r *stackRuntime) DestroyMachine(ctx context.Context, target string) (domain.Machine, error) {
	opCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	return r.cli.machineService().Destroy(opCtx, lifecycle.DestructionRequest{
		Target: target, RemovePublications: true, AllowStackManaged: true,
	})
}

func (r *stackRuntime) DestroyNetwork(ctx context.Context, network domain.Network, options vmstack.DownOptions) error {
	opCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	_, err := r.cli.networkService().Destroy(opCtx, vmnetwork.DestructionRequest{
		Target: network.ID, AllowStackManaged: true,
	})
	cancel()
	if err == nil {
		return nil
	}
	var cleanup *vmnetwork.RuntimeCleanupError
	if !errors.As(err, &cleanup) {
		return err
	}
	var privilege *vmnetwork.HostPrivilegeError
	if errors.As(err, &privilege) {
		arguments := []string{"stack", "down"}
		if options.Force {
			arguments = append(arguments, "--force")
		}
		if options.RemoveOrphans {
			arguments = append(arguments, "--remove-orphans")
		}
		arguments = append(arguments, "-f", options.Source)
		retry, executableErr := r.cli.privilegedVMCommand(arguments...)
		return &diagnostic.Error{Code: diagnostic.CodePermission, Summary: "host privileges are required to delete the stack network", Fields: []diagnostic.Field{{Label: "network", Value: cleanup.Network.Name}, {Label: "required capability", Value: privilege.RequiredCapability()}, {Label: "recovery", Value: "the network record was restored"}}, Hint: fmt.Sprintf("retry stack destruction with '%s'", retry), Cause: err, Related: []error{executableErr}}
	}
	return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "network could not be deleted", Fields: []diagnostic.Field{{Label: "network", Value: cleanup.Network.Name}, {Label: "stage", Value: "remove network runtime"}, {Label: "recovery", Value: "the network record was restored"}}, Hint: "inspect the network runtime before retrying", Cause: err}
}

func (r *stackRuntime) InspectNetworkExports(ctx context.Context, config vmstack.Config) error {
	return r.cli.warnStackExportDrift(ctx, config)
}
