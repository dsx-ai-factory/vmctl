package stack

import (
	"context"
	"errors"

	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/identifier"
	"github.com/awrenn/vm/internal/machinespec"
)

// Up validates the resolved stack inputs, creates missing networks and
// machines in dependency order, starts stopped machines, and performs any
// requested readiness waits.
func (s StackService) Up(ctx context.Context, config Config, targets UpTargets, request UpRequest) (Result, error) {
	if s.Store == nil {
		return Result{}, invalidStackOperation("stack store is unavailable")
	}
	if !targets.valid || targets.stackName != config.Name || request.Config.Name != config.Name {
		return Result{}, invalidStackOperation("resolved stack targets do not match the request")
	}

	order, err := config.VMOrder()
	if err != nil {
		return Result{}, err
	}
	if len(request.Machines) != len(order) {
		return Result{}, invalidStackOperation("resolved machine inputs are incomplete")
	}

	declaredNetworks := make(map[string]struct{}, len(config.Networks))
	networks := make([]domain.Network, 0, len(targets.networks))
	for _, localName := range SortedKeys(config.Networks) {
		name := NetworkName(localName, config.Networks[localName])
		declaredNetworks[name] = struct{}{}
		network, ok := targets.networks[name]
		if !ok {
			return Result{}, invalidStackOperation("resolved network targets are incomplete")
		}
		networks = append(networks, network)
	}
	for _, name := range SortedKeys(targets.networks) {
		if _, declared := declaredNetworks[name]; declared || !targets.networkNew[name] {
			continue
		}
		networks = append(networks, targets.networks[name])
	}

	// ResolveUp happens before image resolution in the CLI. Recheck those
	// targets here so a concurrent resource cannot be adopted or overwritten.
	for _, network := range networks {
		if targets.networkNew[network.Name] {
			_, err := s.Store.ResolveNetwork(ctx, network.Name)
			if errors.Is(err, identifier.ErrNotFound) {
				continue
			}
			if err != nil {
				return Result{}, err
			}
			return Result{}, staleStack("network", network.Name, "the expected identity is no longer absent")
		}
		current, err := s.Store.ResolveNetwork(ctx, network.ID)
		if err != nil {
			return Result{}, err
		}
		if current != network {
			return Result{}, staleStack("network", network.Name, "saved network configuration changed")
		}
	}

	for _, name := range order {
		target, targetOK := targets.machines[name]
		resolved, resolvedOK := request.Machines[name]
		if !targetOK || !resolvedOK || resolved.Spec.ID != target.ID || resolved.Spec.Name != name || resolved.Spec.Stack != config.Name || resolved.Image.ID != resolved.Spec.Image.ID {
			return Result{}, invalidStackOperation("resolved machine targets are incomplete or inconsistent")
		}
		if target.existing != nil {
			if field, different := machinespec.FirstMachineDifference(resolved.Spec, *target.existing); different {
				return Result{}, machineChanged(target.existing.Name, machineDriftLabel(field))
			}
		}

		current, err := s.Store.Resolve(ctx, name)
		if target.existing == nil {
			if errors.Is(err, identifier.ErrNotFound) {
				continue
			}
			if err != nil {
				return Result{}, err
			}
			return Result{}, staleStack("machine", name, "the expected identity is no longer absent")
		}
		if err != nil {
			return Result{}, err
		}
		if current.ID != target.ID || current.Stack != config.Name || current.State != target.existing.State {
			return Result{}, staleStack("machine", name, "saved identity, ownership, or lifecycle state changed")
		}
		if _, different := machinespec.FirstMachineDifference(resolved.Spec, current); different {
			return Result{}, staleStack("machine", name, "saved machine configuration changed")
		}
	}

	if s.Runtime == nil {
		return Result{}, invalidStackOperation("stack runtime is unavailable")
	}

	result := Result{}
	for _, network := range networks {
		if !targets.networkNew[network.Name] {
			continue
		}
		if err := s.Runtime.CreateNetwork(ctx, network); err != nil {
			return result, err
		}
		result.ResourceIDs = append(result.ResourceIDs, network.ID)
	}

	for _, name := range order {
		target := targets.machines[name]
		resolved := request.Machines[name]
		if target.existing == nil {
			machine, err := s.Runtime.CreateMachine(ctx, resolved)
			if err != nil {
				return result, err
			}
			result.ResourceIDs = append(result.ResourceIDs, machine.ID)
		} else if target.existing.State == domain.MachineStopped {
			machine, err := s.Runtime.StartMachine(ctx, target.ID, resolved.WaitReady)
			if err != nil {
				return result, err
			}
			result.ResourceIDs = append(result.ResourceIDs, machine.ID)
		}
		if resolved.WaitReady {
			if err := s.Runtime.WaitMachineReady(ctx, target.ID, resolved.ReadyTimeout); err != nil {
				return result, err
			}
		}
	}

	if err := s.Runtime.InspectNetworkExports(ctx, request.Config); err != nil {
		return result, err
	}
	return result, nil
}
