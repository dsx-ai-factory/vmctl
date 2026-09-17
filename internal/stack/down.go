// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package stack

import (
	"context"
	"errors"
	"sort"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/internal/identifier"
)

// Down validates stack ownership and network dependencies, then stops and
// destroys owned machines before deleting owned networks.
func (s StackService) Down(ctx context.Context, config Config, options DownOptions) (Result, error) {
	if s.Store == nil {
		return Result{}, invalidStackOperation("stack store is unavailable")
	}
	_, registrationErr := s.Store.StackRegistration(ctx, config.Name)
	registered := registrationErr == nil
	if registrationErr != nil && !errors.Is(registrationErr, identifier.ErrNotFound) {
		return Result{}, registrationErr
	}
	machines, err := s.Store.List(ctx)
	if err != nil {
		return Result{}, err
	}
	networks, err := s.Store.ListNetworks(ctx)
	if err != nil {
		return Result{}, err
	}
	volumes, err := s.Store.ListVolumes(ctx)
	if err != nil {
		return Result{}, err
	}
	links, err := s.Store.ListNetworkLinks(ctx)
	if err != nil {
		return Result{}, err
	}

	allOwnedMachines := make(map[string]domain.Machine)
	for _, machine := range machines {
		if machine.Stack == config.Name {
			allOwnedMachines[machine.Name] = machine
		}
	}
	allOwnedNetworks := make(map[string]domain.Network)
	for _, network := range networks {
		if network.Stack == config.Name {
			allOwnedNetworks[network.Name] = network
		}
	}
	var ownedVolumes []domain.Volume
	if options.RemoveVolumes {
		for _, volume := range volumes {
			if volume.Stack == config.Name {
				ownedVolumes = append(ownedVolumes, volume)
			}
		}
		sort.Slice(ownedVolumes, func(i, j int) bool { return ownedVolumes[i].Name > ownedVolumes[j].Name })
	}

	machineScope := make(map[string]struct{}, len(config.VMs)+len(allOwnedMachines))
	for name := range config.VMs {
		machineScope[name] = struct{}{}
	}
	networkScope := make(map[string]struct{}, len(config.Networks)+len(allOwnedNetworks))
	for localName, network := range config.Networks {
		if !network.External {
			networkScope[NetworkName(localName, network)] = struct{}{}
		}
	}
	if options.RemoveOrphans {
		for name := range allOwnedMachines {
			machineScope[name] = struct{}{}
		}
		for name := range allOwnedNetworks {
			networkScope[name] = struct{}{}
		}
	}

	ownedMachines := make(map[string]domain.Machine, len(allOwnedMachines))
	var orphanMachines []string
	for name, machine := range allOwnedMachines {
		if _, selected := machineScope[name]; selected {
			ownedMachines[name] = machine
		} else {
			orphanMachines = append(orphanMachines, name)
		}
	}
	ownedNetworks := make(map[string]domain.Network, len(allOwnedNetworks))
	var orphanNetworks []string
	for name, network := range allOwnedNetworks {
		if _, selected := networkScope[name]; selected {
			ownedNetworks[name] = network
		} else {
			orphanNetworks = append(orphanNetworks, name)
		}
	}
	sort.Strings(orphanMachines)
	sort.Strings(orphanNetworks)
	linksByNetwork := make(map[string]domain.NetworkLink, len(links))
	for _, link := range links {
		linksByNetwork[link.NetworkID] = link
	}
	ownedLinks := make(map[string]domain.NetworkLink)
	for name, network := range ownedNetworks {
		link, exists := linksByNetwork[network.ID]
		if !exists {
			continue
		}
		if link.OwnerStack != config.Name {
			owner := link.OwnerStack
			if owner == "" {
				owner = "imperative"
			}
			return Result{}, &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "stack network has a link owned by another workflow", Fields: []diagnostic.Field{{Label: "network", Value: network.Name}, {Label: "link owner", Value: owner}}, Hint: "remove the link with its owning workflow before retrying stack down"}
		}
		ownedLinks[name] = link
	}

	if err := s.validateNetworkDependencies(ctx, ownedMachines, ownedNetworks, machines, config.Name, options.RemoveOrphans); err != nil {
		return Result{}, err
	}
	orderedMachines, err := orderedOwnedMachines(config, ownedMachines, options.machineOrder)
	if err != nil {
		return Result{}, err
	}
	networkNames := SortedKeys(ownedNetworks)
	sort.Sort(sort.Reverse(sort.StringSlice(networkNames)))

	if s.Runtime == nil {
		return Result{}, invalidStackOperation("stack runtime is unavailable")
	}
	result := Result{OrphanMachines: orphanMachines, OrphanNetworks: orphanNetworks}
	for _, machine := range orderedMachines {
		if machine.State == domain.MachineStopped && machine.Runtime == nil {
			continue
		}
		if machine.State == domain.MachineStopped && !options.Force {
			return result, &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "stack machine runtime recovery is required", Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "runtime generation", Value: machine.Runtime.Generation}}, Hint: "retry stack down with force to terminate the unresolved runtime"}
		}
		var stopped domain.Machine
		if options.Force {
			stopped, err = s.Runtime.KillMachine(ctx, machine.ID)
		} else {
			stopped, err = s.Runtime.StopMachine(ctx, machine.ID)
		}
		if err != nil {
			return result, err
		}
		result.ResourceIDs = append(result.ResourceIDs, stopped.ID)
	}
	for _, machine := range orderedMachines {
		destroyed, err := s.Runtime.DestroyMachine(ctx, machine.ID)
		if err != nil {
			return result, err
		}
		result.ResourceIDs = append(result.ResourceIDs, destroyed.ID)
	}
	if s.RemoveDevices != nil && len(result.OrphanMachines) == 0 {
		if err := s.RemoveDevices(ctx, config.Name); err != nil {
			return result, err
		}
	}
	for _, volume := range ownedVolumes {
		destroyed, err := s.Runtime.DestroyVolume(ctx, volume.ID)
		if err != nil {
			return result, err
		}
		result.ResourceIDs = append(result.ResourceIDs, destroyed.ID)
	}
	for _, name := range networkNames {
		link, exists := ownedLinks[name]
		if !exists {
			continue
		}
		if err := s.Runtime.RemoveNetworkLink(ctx, ownedNetworks[name], config.Name, options); err != nil {
			return result, err
		}
		result.ResourceIDs = append(result.ResourceIDs, link.ID)
	}
	for _, name := range networkNames {
		network := ownedNetworks[name]
		if err := s.Runtime.DestroyNetwork(ctx, network, options); err != nil {
			return result, err
		}
		result.ResourceIDs = append(result.ResourceIDs, network.ID)
	}
	if registered && len(result.OrphanMachines) == 0 && len(result.OrphanNetworks) == 0 {
		if err := s.Store.RemoveStackRegistration(ctx, config.Name); err != nil && !errors.Is(err, identifier.ErrNotFound) {
			return result, err
		}
	}
	return result, nil
}
