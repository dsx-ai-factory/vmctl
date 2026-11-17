// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package app

import (
	"context"
	"time"

	"github.com/NVIDIA/vmctl/internal/device"
	"github.com/NVIDIA/vmctl/internal/domain"
	"github.com/NVIDIA/vmctl/internal/logging"
	"github.com/NVIDIA/vmctl/internal/media"
	vmstack "github.com/NVIDIA/vmctl/internal/stack"
	"github.com/NVIDIA/vmctl/internal/state"
)

// requestRecovery owns the ordering and failure boundary for a foreground pass.
// Resource services retain their operation claims and revalidate saved state.
type requestRecovery struct {
	store          *state.Store
	recoverMachine func(context.Context, string) error
	media          media.Service
	stacks         vmstack.StackService
	devices        *device.Service
	anchor         func(context.Context, string) error
	timeout        time.Duration
	linkNetwork    func(context.Context, string) (domain.Network, error)
}

type recoveryTargets struct {
	// Teardown owns target recovery under its stack claim, including accepting
	// an explicit force upgrade before retrying a pending plan.
	operationReconcilesTarget bool
	hostPort                  int
	link                      string
	machines                  []string
	networks                  []string
	volumes                   []string
	stack                     string
	exact                     bool
}

type recoveryItem struct {
	selected bool
	run      func(context.Context) error
}

type requestRecoveryDone struct{}

func (r requestRecovery) before(ctx context.Context, targets recoveryTargets) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	machineIDs := map[string]bool{}
	networkIDs := map[string]bool{}
	volumeIDs := map[string]bool{}
	for _, target := range targets.machines {
		var machine domain.Machine
		var err error
		if targets.exact {
			machine, err = r.store.MachineByID(ctx, target)
		} else {
			machine, err = r.store.Resolve(ctx, target)
		}
		if err != nil {
			return err
		}
		machineIDs[machine.ID] = true
	}
	for _, target := range targets.networks {
		network, err := r.store.ResolveNetwork(ctx, target)
		if err != nil {
			return err
		}
		networkIDs[network.ID] = true
	}
	for _, target := range targets.volumes {
		volume, err := r.store.ResolveVolume(ctx, target)
		if err != nil {
			return err
		}
		volumeIDs[volume.ID] = true
	}
	if targets.link != "" {
		network, err := r.linkNetwork(ctx, targets.link)
		if err != nil {
			return err
		}
		networkIDs[network.ID] = true
	}
	selectedStack := func(stack string) bool { return targets.stack != "" && stack == targets.stack }
	var items []recoveryItem
	// Inventory failures are represented as work too, so unrelated inventory
	// cannot prevent other resource kinds or the requested operation from running.
	inventoryFailure := func(err error, selected bool) {
		if err != nil {
			items = append(items, recoveryItem{selected, func(context.Context) error { return err }})
		}
	}
	machines, err := r.store.List(ctx)
	inventoryFailure(err, len(machineIDs) != 0 || targets.stack != "")
	for _, machine := range machines {
		for _, publication := range machine.Publications {
			if targets.hostPort != 0 && publication.HostPort == targets.hostPort {
				machineIDs[machine.ID] = true
			}
		}
		if selectedStack(machine.Stack) {
			machineIDs[machine.ID] = true
		}
	}
	volumes, err := r.store.ListVolumes(ctx)
	inventoryFailure(err, len(volumeIDs) != 0 || len(machineIDs) != 0 || targets.stack != "")
	for _, volume := range volumes {
		if volume.Type != domain.VolumeTypeMedia || volume.Phase == domain.VolumeReady {
			continue
		}
		selected := volumeIDs[volume.ID] || machineIDs[volume.OwnerTargetID] || machineIDs[volume.OwnerBMCMachineID] || selectedStack(volume.Stack)
		items = append(items, recoveryItem{selected, func(ctx context.Context) error { return r.media.ReconcileVolume(ctx, volume) }})
	}

	devices, err := r.devices.List(ctx)
	inventoryFailure(err, targets.stack != "" || len(machineIDs) != 0)
	selectedDevices := map[string]bool{}
	for _, d := range devices {
		selected := selectedStack(d.Stack)
		for _, port := range d.Ports {
			selected = selected || machineIDs[port.MachineID]
		}
		selectedDevices[d.ID] = selected
	}
	plans, err := r.store.ListStackTeardowns(ctx)
	inventoryFailure(err, targets.stack != "" || len(machineIDs) != 0 || len(networkIDs) != 0 || len(volumeIDs) != 0)
	for _, plan := range plans {
		selected := selectedStack(plan.Stack)
		for _, id := range plan.Machines {
			selected = selected || machineIDs[id]
		}
		for _, id := range plan.Networks {
			selected = selected || networkIDs[id]
		}
		for _, id := range plan.Devices {
			selected = selected || selectedDevices[id]
		}
		for _, id := range plan.Volumes {
			selected = selected || volumeIDs[id]
		}
		items = append(items, recoveryItem{selected, func(ctx context.Context) error { return r.stacks.ReconcileStack(ctx, plan.Stack) }})
	}

	for _, d := range devices {
		if d.Phase != "deleting" {
			continue
		}
		items = append(items, recoveryItem{selectedDevices[d.ID], func(ctx context.Context) error { return r.devices.Remove(ctx, d.ID) }})
	}

	for _, machine := range machines {
		items = append(items, recoveryItem{machineIDs[machine.ID], func(ctx context.Context) error { return r.recoverMachine(ctx, machine.ID) }})
	}
	if r.anchor != nil {
		networks, err := r.store.ListNetworks(ctx)
		inventoryFailure(err, len(networkIDs) != 0 || targets.stack != "")
		for _, network := range networks {
			if network.NamespacePID < 1 {
				continue
			}
			items = append(items, recoveryItem{networkIDs[network.ID] || selectedStack(network.Stack), func(ctx context.Context) error { return r.anchor(ctx, network.ID) }})
		}
	}
	if targets.operationReconcilesTarget {
		unrelated := make([]recoveryItem, 0, len(items))
		for _, item := range items {
			if !item.selected {
				unrelated = append(unrelated, item)
			}
		}
		items = unrelated
	}
	return runRequestRecovery(ctx, items, r.timeout)
}

func runRequestRecovery(ctx context.Context, items []recoveryItem, timeout time.Duration) error {
	for _, selected := range []bool{false, true} {
		for _, item := range items {
			if item.selected != selected {
				continue
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			attemptCtx, cancel := context.WithTimeout(ctx, timeout)
			err := item.run(attemptCtx)
			if err == nil {
				err = attemptCtx.Err()
			}
			cancel()
			if err == nil {
				continue
			}
			if selected {
				return err
			}
			// Unrelated failures are diagnostic-only; they must not become warnings
			// in the command's output. The background runner also records retries.
			logging.Debug(ctx, "unrelated resource reconciliation failed", "error", err)
		}
	}
	return ctx.Err()
}

func requestTargets(request any) recoveryTargets {
	switch q := request.(type) {
	case MachineTargetRequest:
		return recoveryTargets{machines: []string{q.Target}}
	case StartMachineRequest:
		return recoveryTargets{machines: []string{q.Target}}
	case RestartMachineRequest:
		return recoveryTargets{machines: []string{q.Target}}
	case CloneMachineRequest:
		return recoveryTargets{machines: []string{q.Source}}
	case DestroyMachinesRequest:
		return recoveryTargets{machines: q.Targets}
	case HealthMachinesRequest:
		return recoveryTargets{machines: q.Targets}
	case UnpublishMachinePortRequest:
		return recoveryTargets{hostPort: q.HostPort}
	case PublishMachinePortRequest:
		return recoveryTargets{machines: []string{q.Target}}
	case ListMachinePublicationsRequest:
		if q.Target != "" {
			return recoveryTargets{machines: []string{q.Target}}
		}
	case MachineShellRequest:
		return recoveryTargets{machines: []string{q.Target}}
	case CopyMachineFilesRequest:
		return recoveryTargets{machines: []string{q.Target}}
	case AttachMachineNetworkRequest:
		return recoveryTargets{machines: []string{q.Target}, networks: []string{q.Network}}
	case CheckMachineNetworkDetachRequest:
		return recoveryTargets{machines: []string{q.Target}, networks: []string{q.Network}}
	case DetachMachineNetworkRequest:
		return recoveryTargets{machines: []string{q.Target}, networks: []string{q.Network}}
	case CaptureImageRequest:
		return recoveryTargets{machines: []string{q.Target}}
	case NetworkTargetRequest:
		return recoveryTargets{networks: []string{q.Target}}
	case NetworkLinkTargetRequest:
		return recoveryTargets{link: q.Target}
	case CreateNetworkLinkRequest:
		return recoveryTargets{networks: []string{q.Network}}
	case ReconcileNetworksRequest:
		if q.Machine != "" {
			return recoveryTargets{machines: []string{q.Machine}}
		}
	case VolumeTargetRequest:
		return recoveryTargets{volumes: []string{q.Target}}
	case RemoveVolumesRequest:
		return recoveryTargets{volumes: q.Targets}
	case StackUpRequest:
		return recoveryTargets{stack: q.Config.Name}
	case ApplyStackUpRequest:
		return recoveryTargets{stack: q.Plan.config.Name}
	case StackListRequest:
		return recoveryTargets{stack: q.Config.Name}
	case StackTargetRequest:
		return recoveryTargets{stack: q.Name}
	}
	return recoveryTargets{}
}

// Nested application calls share a pass; they must not recursively sweep the
// catalog while an outer operation owns resource claims.
func withRequestRecovery[Q, R any, F ~func(context.Context, Q) (R, error)](r requestRecovery, operation F) F {
	if operation == nil {
		return nil
	}
	return func(ctx context.Context, request Q) (R, error) {
		if ctx.Value(requestRecoveryDone{}) == nil {
			if err := r.before(ctx, requestTargets(request)); err != nil {
				var zero R
				return zero, err
			}
			ctx = context.WithValue(ctx, requestRecoveryDone{}, true)
		}
		return operation(ctx, request)
	}
}
