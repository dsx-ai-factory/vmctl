package stack

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/awrenn/vm/internal/diagnostic"
	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/identifier"
	"github.com/awrenn/vm/internal/machinespec"
	vmnetwork "github.com/awrenn/vm/internal/network"
)

var ErrStackChanged = errors.New("stack changed during operation")

type Store interface {
	Dir() string
	Resolve(context.Context, string) (domain.Machine, error)
	ResolveNetwork(context.Context, string) (domain.Network, error)
	List(context.Context) ([]domain.Machine, error)
	ListNetworks(context.Context) ([]domain.Network, error)
	ListNetworkPairs(context.Context) ([]domain.NetworkPair, error)
}

// Runtime is the resource-service adapter composed by StackService. It keeps
// stack orchestration independent from CLI parsing and concrete VM/network
// implementations without imposing one lifecycle interface on every resource.
type Runtime interface {
	CreateNetwork(context.Context, domain.Network) error
	CreateMachine(context.Context, ResolvedMachine) (domain.Machine, error)
	StartMachine(context.Context, string, bool) (domain.Machine, error)
	WaitMachineReady(context.Context, string, string) error
	StopMachine(context.Context, string) (domain.Machine, error)
	KillMachine(context.Context, string) (domain.Machine, error)
	DestroyMachine(context.Context, string) (domain.Machine, error)
	DestroyNetwork(context.Context, domain.Network, DownOptions) error
	InspectNetworkExports(context.Context, Config) error
}

type StackService struct {
	Store   Store
	Runtime Runtime
	NewID   func() (string, error)
	Now     func() time.Time
}

func NewStackService(store Store, runtime Runtime) StackService {
	return StackService{Store: store, Runtime: runtime, NewID: identifier.New, Now: time.Now}
}

type stackOperation string

const (
	upOperation   stackOperation = "up"
	stopOperation stackOperation = "stop"
	downOperation stackOperation = "down"
)

type action string

const (
	actionRetain  action = "retain"
	actionCreate  action = "create"
	actionStart   action = "start"
	actionStop    action = "stop"
	actionKill    action = "kill"
	actionDestroy action = "destroy"
)

type stackTarget struct {
	StackName string
	Source    string
}

type networkAction struct {
	Network domain.Network
	Action  action
}

type machineAction struct {
	ID           string
	Name         string
	Action       action
	CurrentState domain.MachineState
	WaitReady    bool
	ReadyTimeout string
}

type stackChange struct {
	operation      stackOperation
	target         stackTarget
	networks       []networkAction
	machines       []machineAction
	force          bool
	removeOrphans  bool
	machineScope   map[string]struct{}
	networkScope   map[string]struct{}
	orphanMachines []string
	orphanNetworks []string
}

type UpTargets struct {
	valid      bool
	stackName  string
	networks   map[string]domain.Network
	networkNew map[string]bool
	machines   map[string]MachineTarget
}

type MachineTarget struct {
	ID       string
	existing *domain.Machine
}

func (t UpTargets) Networks() map[string]domain.Network {
	result := make(map[string]domain.Network, len(t.networks))
	for name, network := range t.networks {
		result[name] = network
	}
	return result
}

func (t UpTargets) Machine(name string) (MachineTarget, bool) {
	target, ok := t.machines[name]
	if !ok {
		return MachineTarget{}, false
	}
	target.existing = nil
	return target, true
}

type ResolvedMachine struct {
	Spec         machinespec.ResolvedMachineSpec
	Image        domain.Image
	WaitReady    bool
	ReadyTimeout string
}

type UpRequest struct {
	Config   Config
	Machines map[string]ResolvedMachine
}

type DownOptions struct {
	Force         bool
	RemoveOrphans bool
	Source        string
}

type Result struct {
	ResourceIDs    []string
	OrphanMachines []string
	OrphanNetworks []string
}

func (s StackService) ResolveUp(ctx context.Context, config Config) (UpTargets, error) {
	if s.Store == nil {
		return UpTargets{}, invalidStackOperation("stack store is unavailable")
	}
	newID := s.NewID
	if newID == nil {
		newID = identifier.New
	}
	now := s.Now
	if now == nil {
		now = time.Now
	}
	targets := UpTargets{
		valid: true, stackName: config.Name,
		networks: make(map[string]domain.Network), networkNew: make(map[string]bool),
		machines: make(map[string]MachineTarget),
	}
	for _, localName := range SortedKeys(config.Networks) {
		configured := config.Networks[localName]
		name := NetworkName(localName, configured)
		existing, err := s.Store.ResolveNetwork(ctx, name)
		if err == nil {
			if !configured.External && existing.Stack != config.Name {
				return UpTargets{}, adoptionError("network", name, existing.Stack, config.Name)
			}
			if !configured.External && existing.MTU != configured.MTU {
				return UpTargets{}, networkChanged(existing, configured.MTU)
			}
			targets.networks[name] = existing
			continue
		}
		if !errors.Is(err, identifier.ErrNotFound) {
			return UpTargets{}, err
		}
		if configured.External {
			return UpTargets{}, externalNetworkNotFound(config.Name, name)
		}
		id, err := newID()
		if err != nil {
			return UpTargets{}, err
		}
		targets.networks[name] = domain.Network{
			ID: id, Name: name, Bridge: vmnetwork.BridgeNameForID(id), MTU: configured.MTU,
			Stack: config.Name, CreatedAt: now().UTC(),
		}
		targets.networkNew[name] = true
	}
	for _, machineName := range SortedKeys(config.VMs) {
		for _, nic := range config.VMs[machineName].NICs {
			name := NICNetworkName(nic.Network, config.Networks)
			if _, ok := targets.networks[name]; ok {
				continue
			}
			network, err := s.Store.ResolveNetwork(ctx, name)
			if err != nil {
				if errors.Is(err, identifier.ErrNotFound) {
					if name == "default" {
						id, idErr := newID()
						if idErr != nil {
							return UpTargets{}, idErr
						}
						targets.networks[name] = domain.Network{
							ID: id, Name: name, Bridge: vmnetwork.BridgeNameForID(id), MTU: 1500,
							CreatedAt: now().UTC(),
						}
						targets.networkNew[name] = true
						continue
					}
					return UpTargets{}, referencedNetworkNotFound(config.Name, machineName, name)
				}
				return UpTargets{}, err
			}
			targets.networks[name] = network
		}
	}
	for _, name := range SortedKeys(config.VMs) {
		existing, err := s.Store.Resolve(ctx, name)
		if err == nil {
			if existing.Stack != config.Name {
				return UpTargets{}, adoptionError("machine", name, existing.Stack, config.Name)
			}
			copy := existing
			targets.machines[name] = MachineTarget{ID: existing.ID, existing: &copy}
			continue
		}
		if !errors.Is(err, identifier.ErrNotFound) {
			return UpTargets{}, err
		}
		id, err := newID()
		if err != nil {
			return UpTargets{}, err
		}
		targets.machines[name] = MachineTarget{ID: id}
	}
	return targets, nil
}

func (s StackService) resolveUpActions(config Config, targets UpTargets, request UpRequest) (stackChange, error) {
	if !targets.valid || targets.stackName != config.Name || request.Config.Name != config.Name {
		return stackChange{}, invalidStackOperation("resolved stack targets do not match the request")
	}
	change := stackChange{
		operation: upOperation, target: stackTarget{StackName: config.Name, Source: config.Source},
	}
	for _, localName := range SortedKeys(config.Networks) {
		name := NetworkName(localName, config.Networks[localName])
		network, ok := targets.networks[name]
		if !ok {
			return stackChange{}, invalidStackOperation("resolved network targets are incomplete")
		}
		action := actionRetain
		if targets.networkNew[name] {
			action = actionCreate
		}
		change.networks = append(change.networks, networkAction{Network: network, Action: action})
	}
	for _, name := range SortedKeys(targets.networks) {
		if !targets.networkNew[name] {
			continue
		}
		declared := false
		for localName, configured := range config.Networks {
			if NetworkName(localName, configured) == name {
				declared = true
				break
			}
		}
		if declared {
			continue
		}
		change.networks = append(change.networks, networkAction{Network: targets.networks[name], Action: actionCreate})
	}
	order, err := config.VMOrder()
	if err != nil {
		return stackChange{}, err
	}
	for _, name := range order {
		target, ok := targets.machines[name]
		resolved, resolvedOK := request.Machines[name]
		if !ok || !resolvedOK || resolved.Spec.ID != target.ID || resolved.Spec.Name != name || resolved.Spec.Stack != config.Name || resolved.Image.ID != resolved.Spec.Image.ID {
			return stackChange{}, invalidStackOperation("resolved machine targets are incomplete or inconsistent")
		}
		action := actionCreate
		state := domain.MachineStopped
		if target.existing != nil {
			if field, different := machinespec.FirstMachineDifference(resolved.Spec, *target.existing); different {
				return stackChange{}, machineChanged(target.existing.Name, machineDriftLabel(field))
			}
			state = target.existing.State
			action = actionRetain
			if state == domain.MachineStopped {
				action = actionStart
			}
		}
		change.machines = append(change.machines, machineAction{
			ID: target.ID, Name: name, Action: action, CurrentState: state,
			WaitReady: resolved.WaitReady, ReadyTimeout: resolved.ReadyTimeout,
		})
	}
	return change, nil
}

func (s StackService) Up(ctx context.Context, config Config, targets UpTargets, request UpRequest) (Result, error) {
	change, err := s.resolveUpActions(config, targets, request)
	if err != nil {
		return Result{}, err
	}
	return s.executeUp(ctx, change, request)
}

func (s StackService) executeUp(ctx context.Context, change stackChange, request UpRequest) (Result, error) {
	if s.Runtime == nil {
		return Result{}, invalidStackOperation("stack runtime is unavailable")
	}
	if len(request.Machines) != len(change.machines) {
		return Result{}, invalidStackOperation("resolved machine inputs are incomplete")
	}
	for _, action := range change.machines {
		resolved, ok := request.Machines[action.Name]
		if !ok || resolved.Spec.ID != action.ID || resolved.WaitReady != action.WaitReady || resolved.ReadyTimeout != action.ReadyTimeout {
			return Result{}, invalidStackOperation("resolved machine inputs are inconsistent")
		}
	}
	if err := s.validateUpSnapshot(ctx, change, request); err != nil {
		return Result{}, err
	}
	result := Result{}
	for _, action := range change.networks {
		if action.Action != actionCreate {
			continue
		}
		if err := s.Runtime.CreateNetwork(ctx, action.Network); err != nil {
			return result, err
		}
		result.ResourceIDs = append(result.ResourceIDs, action.Network.ID)
	}
	for _, action := range change.machines {
		resolved := request.Machines[action.Name]
		switch action.Action {
		case actionCreate:
			machine, err := s.Runtime.CreateMachine(ctx, resolved)
			if err != nil {
				return result, err
			}
			result.ResourceIDs = append(result.ResourceIDs, machine.ID)
		case actionStart:
			machine, err := s.Runtime.StartMachine(ctx, action.ID, action.WaitReady)
			if err != nil {
				return result, err
			}
			result.ResourceIDs = append(result.ResourceIDs, machine.ID)
		}
		if action.WaitReady {
			if err := s.Runtime.WaitMachineReady(ctx, action.ID, action.ReadyTimeout); err != nil {
				return result, err
			}
		}
	}
	if err := s.Runtime.InspectNetworkExports(ctx, request.Config); err != nil {
		return result, err
	}
	return result, nil
}

func (s StackService) resolveStopActions(ctx context.Context, config Config, selected []string) (stackChange, error) {
	if s.Store == nil {
		return stackChange{}, invalidStackOperation("stack store is unavailable")
	}
	wanted := make(map[string]bool, len(selected))
	for _, name := range selected {
		if _, ok := config.VMs[name]; !ok {
			return stackChange{}, stackMachineNotFound(config.Name, name)
		}
		wanted[name] = true
	}
	order, err := config.VMOrder()
	if err != nil {
		return stackChange{}, err
	}
	change := stackChange{operation: stopOperation, target: stackTarget{StackName: config.Name, Source: config.Source}}
	for index := len(order) - 1; index >= 0; index-- {
		name := order[index]
		if len(wanted) != 0 && !wanted[name] {
			continue
		}
		machine, err := s.Store.Resolve(ctx, name)
		if errors.Is(err, identifier.ErrNotFound) {
			change.machines = append(change.machines, machineAction{Name: name, Action: actionRetain})
			continue
		}
		if err != nil {
			return stackChange{}, err
		}
		if machine.Stack != config.Name {
			return stackChange{}, machineOwnershipError(name, config.Name, machine.Stack)
		}
		if machine.State == domain.MachineStopped {
			change.machines = append(change.machines, machineAction{ID: machine.ID, Name: name, Action: actionRetain, CurrentState: machine.State})
			continue
		}
		change.machines = append(change.machines, machineAction{ID: machine.ID, Name: name, Action: actionStop, CurrentState: machine.State})
	}
	return change, nil
}

func (s StackService) Stop(ctx context.Context, config Config, selected []string) (Result, error) {
	change, err := s.resolveStopActions(ctx, config, selected)
	if err != nil {
		return Result{}, err
	}
	return s.executeStop(ctx, change)
}

func (s StackService) executeStop(ctx context.Context, change stackChange) (Result, error) {
	if s.Runtime == nil {
		return Result{}, invalidStackOperation("stack runtime is unavailable")
	}
	if err := s.validateStopSnapshot(ctx, change); err != nil {
		return Result{}, err
	}
	result := Result{}
	for _, action := range change.machines {
		if action.Action != actionStop {
			continue
		}
		machine, err := s.Runtime.StopMachine(ctx, action.ID)
		if err != nil {
			return result, err
		}
		result.ResourceIDs = append(result.ResourceIDs, machine.ID)
	}
	return result, nil
}

func (s StackService) resolveDownActions(ctx context.Context, config Config, options DownOptions) (stackChange, error) {
	if s.Store == nil {
		return stackChange{}, invalidStackOperation("stack store is unavailable")
	}
	machines, err := s.Store.List(ctx)
	if err != nil {
		return stackChange{}, err
	}
	networks, err := s.Store.ListNetworks(ctx)
	if err != nil {
		return stackChange{}, err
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
	if err := s.validateNetworkDependencies(ctx, ownedMachines, ownedNetworks, machines, config.Name, options.RemoveOrphans); err != nil {
		return stackChange{}, err
	}
	change := stackChange{
		operation: downOperation, target: stackTarget{StackName: config.Name, Source: config.Source},
		force: options.Force, removeOrphans: options.RemoveOrphans,
		machineScope: machineScope, networkScope: networkScope,
		orphanMachines: orphanMachines, orphanNetworks: orphanNetworks,
	}
	orderedMachines, err := orderedOwnedMachines(config, ownedMachines)
	if err != nil {
		return stackChange{}, err
	}
	for _, machine := range orderedMachines {
		action := actionStop
		if options.Force {
			action = actionKill
		}
		change.machines = append(change.machines, machineAction{ID: machine.ID, Name: machine.Name, Action: action, CurrentState: machine.State})
	}
	networkNames := SortedKeys(ownedNetworks)
	sort.Sort(sort.Reverse(sort.StringSlice(networkNames)))
	for _, name := range networkNames {
		change.networks = append(change.networks, networkAction{Network: ownedNetworks[name], Action: actionDestroy})
	}
	return change, nil
}

func (s StackService) Down(ctx context.Context, config Config, options DownOptions) (Result, error) {
	change, err := s.resolveDownActions(ctx, config, options)
	if err != nil {
		return Result{}, err
	}
	return s.executeDown(ctx, change)
}

func (s StackService) executeDown(ctx context.Context, change stackChange) (Result, error) {
	if s.Runtime == nil {
		return Result{}, invalidStackOperation("stack runtime is unavailable")
	}
	if err := s.validateDownSnapshot(ctx, change); err != nil {
		return Result{}, err
	}
	result := Result{
		OrphanMachines: append([]string(nil), change.orphanMachines...),
		OrphanNetworks: append([]string(nil), change.orphanNetworks...),
	}
	for _, action := range change.machines {
		if action.CurrentState == domain.MachineStopped {
			continue
		}
		var machine domain.Machine
		var err error
		if change.force {
			machine, err = s.Runtime.KillMachine(ctx, action.ID)
		} else {
			machine, err = s.Runtime.StopMachine(ctx, action.ID)
		}
		if err != nil {
			return result, err
		}
		result.ResourceIDs = append(result.ResourceIDs, machine.ID)
	}
	for _, action := range change.machines {
		machine, err := s.Runtime.DestroyMachine(ctx, action.ID)
		if err != nil {
			return result, err
		}
		result.ResourceIDs = append(result.ResourceIDs, machine.ID)
	}
	for _, action := range change.networks {
		if err := s.Runtime.DestroyNetwork(ctx, action.Network, DownOptions{
			Force: change.force, RemoveOrphans: change.removeOrphans, Source: change.target.Source,
		}); err != nil {
			return result, err
		}
		result.ResourceIDs = append(result.ResourceIDs, action.Network.ID)
	}
	return result, nil
}

func (s StackService) validateUpSnapshot(ctx context.Context, change stackChange, request UpRequest) error {
	if s.Store == nil {
		return invalidStackOperation("stack store is unavailable")
	}
	for _, action := range change.networks {
		target := action.Network.ID
		if action.Action == actionCreate {
			target = action.Network.Name
		}
		current, err := s.Store.ResolveNetwork(ctx, target)
		if action.Action == actionCreate {
			if errors.Is(err, identifier.ErrNotFound) {
				continue
			}
			if err != nil {
				return err
			}
			return staleStack("network", action.Network.Name, "the expected identity is no longer absent")
		}
		if err != nil {
			return err
		}
		if current != action.Network {
			return staleStack("network", action.Network.Name, "saved network configuration changed")
		}
	}
	for _, action := range change.machines {
		resolved := request.Machines[action.Name]
		current, err := s.Store.Resolve(ctx, action.Name)
		if action.Action == actionCreate {
			if errors.Is(err, identifier.ErrNotFound) {
				continue
			}
			if err != nil {
				return err
			}
			return staleStack("machine", action.Name, "the expected identity is no longer absent")
		}
		if err != nil {
			return err
		}
		if current.ID != action.ID || current.Stack != change.target.StackName || current.State != action.CurrentState {
			return staleStack("machine", action.Name, "saved identity, ownership, or lifecycle state changed")
		}
		if _, different := machinespec.FirstMachineDifference(resolved.Spec, current); different {
			return staleStack("machine", action.Name, "saved machine configuration changed")
		}
	}
	return nil
}

func (s StackService) validateStopSnapshot(ctx context.Context, change stackChange) error {
	if s.Store == nil {
		return invalidStackOperation("stack store is unavailable")
	}
	for _, action := range change.machines {
		current, err := s.Store.Resolve(ctx, action.Name)
		if action.ID == "" {
			if errors.Is(err, identifier.ErrNotFound) {
				continue
			}
			if err != nil {
				return err
			}
			return staleStack("machine", action.Name, "a previously absent machine appeared")
		}
		if err != nil {
			return err
		}
		if current.ID != action.ID || current.Stack != change.target.StackName || current.State != action.CurrentState {
			return staleStack("machine", action.Name, "saved identity, ownership, or lifecycle state changed")
		}
	}
	return nil
}

func (s StackService) validateDownSnapshot(ctx context.Context, change stackChange) error {
	if s.Store == nil {
		return invalidStackOperation("stack store is unavailable")
	}
	machines, err := s.Store.List(ctx)
	if err != nil {
		return err
	}
	networks, err := s.Store.ListNetworks(ctx)
	if err != nil {
		return err
	}
	expectedMachines := make(map[string]machineAction, len(change.machines))
	for _, action := range change.machines {
		expectedMachines[action.Name] = action
	}
	expectedNetworks := make(map[string]networkAction, len(change.networks))
	for _, action := range change.networks {
		expectedNetworks[action.Network.Name] = action
	}
	allMachinesByName := make(map[string]domain.Machine, len(machines))
	for _, machine := range machines {
		allMachinesByName[machine.Name] = machine
	}
	ownedMachines := make(map[string]domain.Machine, len(expectedMachines))
	for name := range change.machineScope {
		current, exists := allMachinesByName[name]
		action, expected := expectedMachines[name]
		if !expected {
			if exists && current.Stack == change.target.StackName {
				return staleStack("machine", name, "a previously absent machine appeared")
			}
			continue
		}
		if !exists || current.ID != action.ID || current.Stack != change.target.StackName || current.State != action.CurrentState {
			return staleStack("machine", name, "owned machine identity, ownership, or lifecycle state changed")
		}
		ownedMachines[name] = current
	}
	if change.removeOrphans {
		for _, machine := range machines {
			if machine.Stack == change.target.StackName {
				if _, expected := expectedMachines[machine.Name]; !expected {
					return staleStack("machine", machine.Name, "owned machine set changed")
				}
			}
		}
	}
	allNetworksByName := make(map[string]domain.Network, len(networks))
	for _, network := range networks {
		allNetworksByName[network.Name] = network
	}
	ownedNetworks := make(map[string]domain.Network, len(expectedNetworks))
	for name := range change.networkScope {
		current, exists := allNetworksByName[name]
		action, expected := expectedNetworks[name]
		if !expected {
			if exists && current.Stack == change.target.StackName {
				return staleStack("network", name, "a previously absent network appeared")
			}
			continue
		}
		if !exists || current != action.Network {
			return staleStack("network", name, "owned network identity, ownership, or configuration changed")
		}
		ownedNetworks[name] = current
	}
	if change.removeOrphans {
		for _, network := range networks {
			if network.Stack == change.target.StackName {
				if _, expected := expectedNetworks[network.Name]; !expected {
					return staleStack("network", network.Name, "owned network set changed")
				}
			}
		}
	}
	if err := s.validateNetworkDependencies(ctx, ownedMachines, ownedNetworks, machines, change.target.StackName, change.removeOrphans); err != nil {
		return err
	}
	return nil
}

func (s StackService) validateNetworkDependencies(ctx context.Context, ownedMachines map[string]domain.Machine, ownedNetworks map[string]domain.Network, allMachines []domain.Machine, stackName string, removeOrphans bool) error {
	pairs, err := s.Store.ListNetworkPairs(ctx)
	if err != nil {
		return err
	}
	for _, network := range ownedNetworks {
		for _, pair := range pairs {
			if pair.LocalNetworkID == network.ID || pairUsesNetwork(pair, network.ID) {
				return networkPairDependency(s.Store.Dir(), network.Name, pair.ID)
			}
		}
		var attached, retainedOrphans []string
		for _, machine := range allMachines {
			if _, removed := ownedMachines[machine.Name]; removed {
				continue
			}
			for _, nic := range machine.NICs {
				if nic.NetworkID == network.ID || nic.NetworkName == network.Name {
					attached = append(attached, machine.Name)
					if machine.Stack == stackName && !removeOrphans {
						retainedOrphans = append(retainedOrphans, machine.Name)
					}
					break
				}
			}
		}
		if len(attached) != 0 {
			sort.Strings(attached)
			fields := []diagnostic.Field{{Label: "network", Value: network.Name}, {Label: "attached machines", Lines: attached}}
			hint := "destroy or detach the attached machines before deleting the network"
			if len(retainedOrphans) != 0 {
				sort.Strings(retainedOrphans)
				fields = append(fields, diagnostic.Field{Label: "retained orphan machines", Lines: retainedOrphans})
				hint = "rerun stack teardown with '--remove-orphans'; detach any remaining listed machines first"
			}
			return &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "network cannot be deleted while machines use it", Fields: fields, Hint: hint}
		}
	}
	return nil
}

func orderedOwnedMachines(config Config, owned map[string]domain.Machine) ([]domain.Machine, error) {
	order, err := config.VMOrder()
	if err != nil {
		return nil, err
	}
	result := make([]domain.Machine, 0, len(owned))
	used := make(map[string]bool, len(owned))
	for index := len(order) - 1; index >= 0; index-- {
		if machine, ok := owned[order[index]]; ok {
			result = append(result, machine)
			used[machine.Name] = true
		}
	}
	extra := make([]string, 0, len(owned)-len(result))
	for name := range owned {
		if !used[name] {
			extra = append(extra, name)
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(extra)))
	for _, name := range extra {
		result = append(result, owned[name])
	}
	return result, nil
}

func pairUsesNetwork(pair domain.NetworkPair, networkID string) bool {
	for _, segment := range pair.Segments {
		if segment.NetworkID == networkID {
			return true
		}
	}
	return false
}

func invalidStackOperation(problem string) error {
	return &diagnostic.Error{Code: diagnostic.CodeInternal, Summary: "stack operation is unavailable", Fields: []diagnostic.Field{{Label: "problem", Value: problem}}}
}

func staleStack(resource, name, problem string) error {
	return &diagnostic.Error{
		Code: diagnostic.CodeConflict, Summary: "stack changed during the operation",
		Fields: []diagnostic.Field{{Label: resource, Value: name}, {Label: "change", Value: problem}},
		Hint:   "inspect the stack and retry the operation", Cause: ErrStackChanged,
	}
}

func NetworkName(local string, network NetworkConfig) string {
	if network.Name != "" {
		return network.Name
	}
	return local
}

func NICNetworkName(local string, networks map[string]NetworkConfig) string {
	if local == "default" {
		return local
	}
	network, declared := networks[local]
	if !declared {
		return local
	}
	return NetworkName(local, network)
}

func adoptionError(resource, name, owner, requestedStack string) error {
	if owner == "" {
		return &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "stack cannot adopt an existing " + resource, Fields: []diagnostic.Field{{Label: resource, Value: name}, {Label: "existing owner", Value: "unmanaged"}, {Label: "requested stack", Value: requestedStack}}, Hint: "rename or destroy the existing " + resource}
	}
	return &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "stack cannot adopt a resource owned by another stack", Fields: []diagnostic.Field{{Label: resource, Value: name}, {Label: "existing stack", Value: owner}, {Label: "requested stack", Value: requestedStack}}, Hint: "use the owning stack file to remove or rename the existing resource"}
}

func networkChanged(existing domain.Network, requestedMTU int) error {
	return &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "stack network configuration changed", Fields: []diagnostic.Field{{Label: "network", Value: existing.Name}, {Label: "current MTU", Value: fmt.Sprint(existing.MTU)}, {Label: "requested MTU", Value: fmt.Sprint(requestedMTU)}}, Hint: "run 'vm stack down' before recreating it"}
}

func machineChanged(machine, field string) error {
	return &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "stack machine configuration changed", Fields: []diagnostic.Field{{Label: "machine", Value: machine}, {Label: "changed field", Value: field}}, Hint: "run 'vm stack down' before recreating it"}
}

func machineDriftLabel(field machinespec.Field) string {
	switch field {
	case machinespec.FieldIdentity, machinespec.FieldStack:
		return "machine configuration"
	case machinespec.FieldImage:
		return "image"
	case machinespec.FieldArch:
		return "architecture"
	case machinespec.FieldMachineType:
		return "machine type"
	case machinespec.FieldCPUModel:
		return "CPU model"
	case machinespec.FieldCPUs:
		return "CPU count"
	case machinespec.FieldMemory:
		return "memory"
	case machinespec.FieldNICModel:
		return "NIC model"
	case machinespec.FieldFirmware:
		return "firmware"
	case machinespec.FieldNICs:
		return "network configuration"
	case machinespec.FieldAllowEgress:
		return "egress configuration"
	case machinespec.FieldPublications:
		return "port publications"
	case machinespec.FieldEnvironment:
		return "environment"
	case machinespec.FieldBootOnceNetwork, machinespec.FieldSSHUser:
		return "image configuration"
	case machinespec.FieldProbes:
		return "probe configuration"
	default:
		return string(field)
	}
}

func externalNetworkNotFound(stackName, network string) error {
	return &diagnostic.Error{Code: diagnostic.CodeNotFound, Summary: "external network not found", Fields: []diagnostic.Field{{Label: "stack", Value: stackName}, {Label: "requested network", Value: network}}, Hint: "create the network before running the stack"}
}

func referencedNetworkNotFound(stackName, machine, network string) error {
	return &diagnostic.Error{Code: diagnostic.CodeNotFound, Summary: "referenced network not found", Fields: []diagnostic.Field{{Label: "stack", Value: stackName}, {Label: "machine", Value: machine}, {Label: "requested network", Value: network}}, Hint: "create the network or declare it under 'networks' before running the stack"}
}

func stackMachineNotFound(stackName, machine string) error {
	return &diagnostic.Error{Code: diagnostic.CodeNotFound, Summary: "stack machine not found", Fields: []diagnostic.Field{{Label: "stack", Value: stackName}, {Label: "requested machine", Value: machine}}}
}

func machineOwnershipError(machine, requested, existing string) error {
	return &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "machine is owned by another stack", Fields: []diagnostic.Field{{Label: "machine", Value: machine}, {Label: "requested stack", Value: requested}, {Label: "existing stack", Value: existing}}, Hint: "use the owning stack file to manage the machine"}
}

func networkPairDependency(stateDir, network, pairID string) error {
	return &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "network cannot be deleted while it belongs to a pair", Fields: []diagnostic.Field{{Label: "network", Value: network}, {Label: "network pair", Value: pairID}}, Hint: fmt.Sprintf("run 'sudo vm --state-dir %q network pair remove %s' first, then retry deletion", stateDir, pairID)}
}
