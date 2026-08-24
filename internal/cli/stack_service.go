// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"os"

	"github.com/awrenn/vm/internal/app"
	"github.com/awrenn/vm/internal/domain"
	vmstack "github.com/awrenn/vm/internal/stack"
)

func (c *CLI) stackApplicationService() app.StackService {
	if c.useRuntimeFactory {
		return c.application.Stacks
	}
	resourceMachines := c.machineService()
	resourceNetworks := c.networkService()
	var waitReady app.WaitMachineReady
	if c.Ready != nil {
		waitReady = func(waitCtx, _ context.Context, machine domain.Machine) error {
			return c.Ready.Wait(waitCtx, machine)
		}
	} else if c.Probes != nil {
		waitReady = func(waitCtx, saveCtx context.Context, machine domain.Machine) error {
			observation, waitErr := c.Probes.Wait(waitCtx, machine, "readiness")
			if saveErr := c.saveObservation(saveCtx, machine.ID, observation); saveErr != nil {
				return saveErr
			}
			return waitErr
		}
	}
	runtime := app.NewStackRuntime(app.StackRuntimeConfig{
		Store:                 c.Store,
		CreateNetwork:         resourceNetworks.Create,
		DestroyNetwork:        resourceNetworks.Destroy,
		CreateMachine:         resourceMachines.Create,
		ConfigurePowerBinding: c.Store.ConfigurePowerBinding,
		AttachMachineNetwork:  resourceMachines.AttachStackNetwork,
		UpdateMachineNetworks: resourceMachines.UpdateStackNetworks,
		StartMachine:          resourceMachines.Start,
		StopMachine:           resourceMachines.Stop,
		KillMachine:           resourceMachines.Kill,
		DestroyMachine:        resourceMachines.Destroy,
		WaitReady:             waitReady,
		ExportObserver:        c.networkExportManager(),
		Emit:                  c.emitApplicationEvent,
	})
	resource := vmstack.NewStackService(c.Store, runtime)
	images := c.imageApplicationService()
	var reconcile app.ReconcileRuntime
	if c.Reconciler != nil {
		reconcile = c.Reconciler.Reconcile
	}
	return app.NewStackService(app.StackServiceConfig{
		ResolveUpResolved: resource.ResolveUp,
		UpResolved:        resource.Up,
		StopResolved:      resource.Stop,
		DownResolved:      resource.Down,
		BuildImage:        images.Build,
		ResolveImage:      c.Store.ResolveImage,
		ResolveNetwork: func(ctx context.Context, target string) (domain.Network, error) {
			return c.resolveNetwork(ctx, target)
		},
		Reconcile: reconcile, LookupEnv: os.LookupEnv,
		HostArchitecture: c.HostArchitecture, AllowReadinessWithoutProbe: c.Ready != nil,
	})
}
