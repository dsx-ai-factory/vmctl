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
	"github.com/awrenn/vm/internal/mutation"
	vmnetwork "github.com/awrenn/vm/internal/network"
)

var ErrInvalidPlan = errors.New("invalid stack lifecycle plan")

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

type Operation = mutation.Operation

const (
	OperationUp   Operation = "up"
	OperationStop Operation = "stop"
	OperationDown Operation = "down"
)

type Step = mutation.Step

const (
	StepCreateNetwork        Step = "create-network"
	StepCreateMachine        Step = "create-machine"
	StepStartMachine         Step = "start-machine"
	StepWaitMachineReady     Step = "wait-machine-ready"
	StepStopMachine          Step = "stop-machine"
	StepKillMachine          Step = "kill-machine"
	StepDestroyMachine       Step = "destroy-machine"
	StepDestroyNetwork       Step = "destroy-network"
	StepInspectNetworkExport Step = "inspect-network-exports"
)

type ReconciliationPolicy = mutation.ReconciliationPolicy

const (
	ReconciliationNone           ReconciliationPolicy = "none"
	ReconciliationInspectExports ReconciliationPolicy = "inspect-network-exports"
)

type Action string

const (
	ActionRetain  Action = "retain"
	ActionCreate  Action = "create"
	ActionStart   Action = "start"
	ActionStop    Action = "stop"
	ActionKill    Action = "kill"
	ActionDestroy Action = "destroy"
)

type Target struct {
	StackName string
	Source    string
}

type NetworkAction struct {
	Network domain.Network
	Action  Action
}

type MachineAction struct {
	ID           string
	Name         string
	Action       Action
	CurrentState domain.MachineState
	WaitReady    bool
	ReadyTimeout string
}

type Plan struct {
	valid          bool
	operation      Operation
	target         Target
	steps          []Step
	networks       []NetworkAction
	machines       []MachineAction
	reconciliation ReconciliationPolicy
	force          bool
}

func (p Plan) Resource() mutation.ResourceRef {
	return mutation.ResourceRef{Kind: mutation.ResourceStack, ID: p.target.StackName}
}

func (p Plan) Operation() Operation                 { return p.operation }
func (p Plan) Target() Target                       { return p.target }
func (p Plan) Reconciliation() ReconciliationPolicy { return p.reconciliation }
func (p Plan) Force() bool                          { return p.force }
func (p Plan) Steps() []Step                        { return append([]Step(nil), p.steps...) }
func (p Plan) NetworkActions() []NetworkAction      { return append([]NetworkAction(nil), p.networks...) }
func (p Plan) MachineActions() []MachineAction      { return append([]MachineAction(nil), p.machines...) }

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
	Force  bool
	Source string
}

type ApplyResult struct {
	ResourceIDs []string
}

func (s StackService) ResolveUp(ctx context.Context, config Config) (UpTargets, error) {
	if s.Store == nil {
		return UpTargets{}, invalidPlan("stack store is unavailable")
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

func (s StackService) PlanUp(config Config, targets UpTargets, request UpRequest) (Plan, error) {
	if !targets.valid || targets.stackName != config.Name || request.Config.Name != config.Name {
		return Plan{}, invalidPlan("resolved stack targets do not match the request")
	}
	plan := Plan{
		valid: true, operation: OperationUp, target: Target{StackName: config.Name, Source: config.Source},
		reconciliation: ReconciliationInspectExports,
	}
	for _, localName := range SortedKeys(config.Networks) {
		name := NetworkName(localName, config.Networks[localName])
		network, ok := targets.networks[name]
		if !ok {
			return Plan{}, invalidPlan("resolved network targets are incomplete")
		}
		action := ActionRetain
		if targets.networkNew[name] {
			action = ActionCreate
			plan.steps = append(plan.steps, StepCreateNetwork)
		}
		plan.networks = append(plan.networks, NetworkAction{Network: network, Action: action})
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
		plan.networks = append(plan.networks, NetworkAction{Network: targets.networks[name], Action: ActionCreate})
		plan.steps = append(plan.steps, StepCreateNetwork)
	}
	order, err := config.VMOrder()
	if err != nil {
		return Plan{}, err
	}
	for _, name := range order {
		target, ok := targets.machines[name]
		resolved, resolvedOK := request.Machines[name]
		if !ok || !resolvedOK || resolved.Spec.ID != target.ID || resolved.Spec.Name != name || resolved.Spec.Stack != config.Name || resolved.Image.ID != resolved.Spec.Image.ID {
			return Plan{}, invalidPlan("resolved machine targets are incomplete or inconsistent")
		}
		action := ActionCreate
		state := domain.MachineStopped
		if target.existing != nil {
			if field, different := machinespec.FirstMachineDifference(resolved.Spec, *target.existing); different {
				return Plan{}, machineChanged(target.existing.Name, machineDriftLabel(field))
			}
			state = target.existing.State
			action = ActionRetain
			if state == domain.MachineStopped {
				action = ActionStart
			}
		}
		plan.machines = append(plan.machines, MachineAction{
			ID: target.ID, Name: name, Action: action, CurrentState: state,
			WaitReady: resolved.WaitReady, ReadyTimeout: resolved.ReadyTimeout,
		})
		switch action {
		case ActionCreate:
			plan.steps = append(plan.steps, StepCreateMachine)
		case ActionStart:
			plan.steps = append(plan.steps, StepStartMachine)
		}
		if resolved.WaitReady {
			plan.steps = append(plan.steps, StepWaitMachineReady)
		}
	}
	plan.steps = append(plan.steps, StepInspectNetworkExport)
	return plan, nil
}

func (s StackService) ApplyUp(ctx context.Context, plan Plan, request UpRequest) (ApplyResult, error) {
	if err := validateApply(plan, request.Config.Name, OperationUp); err != nil {
		return ApplyResult{}, err
	}
	if s.Runtime == nil {
		return ApplyResult{}, invalidPlan("stack runtime is unavailable")
	}
	if len(request.Machines) != len(plan.machines) {
		return ApplyResult{}, invalidPlan("stack apply request does not match its plan")
	}
	for _, action := range plan.machines {
		resolved, ok := request.Machines[action.Name]
		if !ok || resolved.Spec.ID != action.ID || resolved.WaitReady != action.WaitReady || resolved.ReadyTimeout != action.ReadyTimeout {
			return ApplyResult{}, invalidPlan("stack apply request does not match its plan")
		}
	}
	if err := s.validateUpSnapshot(ctx, plan, request); err != nil {
		return ApplyResult{}, err
	}
	result := ApplyResult{}
	for _, action := range plan.networks {
		if action.Action != ActionCreate {
			continue
		}
		if err := s.Runtime.CreateNetwork(ctx, action.Network); err != nil {
			return result, err
		}
		result.ResourceIDs = append(result.ResourceIDs, action.Network.ID)
	}
	for _, action := range plan.machines {
		resolved := request.Machines[action.Name]
		switch action.Action {
		case ActionCreate:
			machine, err := s.Runtime.CreateMachine(ctx, resolved)
			if err != nil {
				return result, err
			}
			result.ResourceIDs = append(result.ResourceIDs, machine.ID)
		case ActionStart:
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

func (s StackService) PlanStop(ctx context.Context, config Config, selected []string) (Plan, error) {
	if s.Store == nil {
		return Plan{}, invalidPlan("stack store is unavailable")
	}
	wanted := make(map[string]bool, len(selected))
	for _, name := range selected {
		if _, ok := config.VMs[name]; !ok {
			return Plan{}, stackMachineNotFound(config.Name, name)
		}
		wanted[name] = true
	}
	order, err := config.VMOrder()
	if err != nil {
		return Plan{}, err
	}
	plan := Plan{valid: true, operation: OperationStop, target: Target{StackName: config.Name, Source: config.Source}, reconciliation: ReconciliationNone}
	for index := len(order) - 1; index >= 0; index-- {
		name := order[index]
		if len(wanted) != 0 && !wanted[name] {
			continue
		}
		machine, err := s.Store.Resolve(ctx, name)
		if errors.Is(err, identifier.ErrNotFound) {
			plan.machines = append(plan.machines, MachineAction{Name: name, Action: ActionRetain})
			continue
		}
		if err != nil {
			return Plan{}, err
		}
		if machine.Stack != config.Name {
			return Plan{}, machineOwnershipError(name, config.Name, machine.Stack)
		}
		if machine.State == domain.MachineStopped {
			plan.machines = append(plan.machines, MachineAction{ID: machine.ID, Name: name, Action: ActionRetain, CurrentState: machine.State})
			continue
		}
		plan.machines = append(plan.machines, MachineAction{ID: machine.ID, Name: name, Action: ActionStop, CurrentState: machine.State})
		plan.steps = append(plan.steps, StepStopMachine)
	}
	return plan, nil
}

func (s StackService) ApplyStop(ctx context.Context, plan Plan) (ApplyResult, error) {
	if err := validateApply(plan, plan.target.StackName, OperationStop); err != nil {
		return ApplyResult{}, err
	}
	if s.Runtime == nil {
		return ApplyResult{}, invalidPlan("stack runtime is unavailable")
	}
	if err := s.validateStopSnapshot(ctx, plan); err != nil {
		return ApplyResult{}, err
	}
	result := ApplyResult{}
	for _, action := range plan.machines {
		if action.Action != ActionStop {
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

func (s StackService) PlanDown(ctx context.Context, config Config, options DownOptions) (Plan, error) {
	if s.Store == nil {
		return Plan{}, invalidPlan("stack store is unavailable")
	}
	machines, err := s.Store.List(ctx)
	if err != nil {
		return Plan{}, err
	}
	networks, err := s.Store.ListNetworks(ctx)
	if err != nil {
		return Plan{}, err
	}
	ownedMachines := make(map[string]domain.Machine)
	for _, machine := range machines {
		if machine.Stack == config.Name {
			ownedMachines[machine.Name] = machine
		}
	}
	ownedNetworks := make(map[string]domain.Network)
	for _, network := range networks {
		if network.Stack == config.Name {
			ownedNetworks[network.Name] = network
		}
	}
	if err := s.validateNetworkDependencies(ctx, ownedMachines, ownedNetworks, machines); err != nil {
		return Plan{}, err
	}
	plan := Plan{
		valid: true, operation: OperationDown, target: Target{StackName: config.Name, Source: config.Source},
		reconciliation: ReconciliationNone, force: options.Force,
	}
	for _, machine := range orderedOwnedMachines(config, ownedMachines) {
		action := ActionStop
		step := StepStopMachine
		if options.Force {
			action, step = ActionKill, StepKillMachine
		}
		if machine.State != domain.MachineStopped {
			plan.steps = append(plan.steps, step)
		}
		plan.steps = append(plan.steps, StepDestroyMachine)
		plan.machines = append(plan.machines, MachineAction{ID: machine.ID, Name: machine.Name, Action: action, CurrentState: machine.State})
	}
	networkNames := SortedKeys(ownedNetworks)
	sort.Sort(sort.Reverse(sort.StringSlice(networkNames)))
	for _, name := range networkNames {
		plan.networks = append(plan.networks, NetworkAction{Network: ownedNetworks[name], Action: ActionDestroy})
		plan.steps = append(plan.steps, StepDestroyNetwork)
	}
	return plan, nil
}

func (s StackService) ApplyDown(ctx context.Context, plan Plan) (ApplyResult, error) {
	if err := validateApply(plan, plan.target.StackName, OperationDown); err != nil {
		return ApplyResult{}, err
	}
	if s.Runtime == nil {
		return ApplyResult{}, invalidPlan("stack runtime is unavailable")
	}
	if err := s.validateDownSnapshot(ctx, plan); err != nil {
		return ApplyResult{}, err
	}
	result := ApplyResult{}
	for _, action := range plan.machines {
		if action.CurrentState == domain.MachineStopped {
			continue
		}
		var machine domain.Machine
		var err error
		if plan.force {
			machine, err = s.Runtime.KillMachine(ctx, action.ID)
		} else {
			machine, err = s.Runtime.StopMachine(ctx, action.ID)
		}
		if err != nil {
			return result, err
		}
		result.ResourceIDs = append(result.ResourceIDs, machine.ID)
	}
	for _, action := range plan.machines {
		machine, err := s.Runtime.DestroyMachine(ctx, action.ID)
		if err != nil {
			return result, err
		}
		result.ResourceIDs = append(result.ResourceIDs, machine.ID)
	}
	for _, action := range plan.networks {
		if err := s.Runtime.DestroyNetwork(ctx, action.Network, DownOptions{Force: plan.force, Source: plan.target.Source}); err != nil {
			return result, err
		}
		result.ResourceIDs = append(result.ResourceIDs, action.Network.ID)
	}
	return result, nil
}

func (s StackService) validateUpSnapshot(ctx context.Context, plan Plan, request UpRequest) error {
	if s.Store == nil {
		return invalidPlan("stack store is unavailable")
	}
	for _, action := range plan.networks {
		target := action.Network.ID
		if action.Action == ActionCreate {
			target = action.Network.Name
		}
		current, err := s.Store.ResolveNetwork(ctx, target)
		if action.Action == ActionCreate {
			if errors.Is(err, identifier.ErrNotFound) {
				continue
			}
			if err != nil {
				return err
			}
			return stalePlan("network", action.Network.Name, "the planned identity is no longer absent")
		}
		if err != nil {
			return err
		}
		if current != action.Network {
			return stalePlan("network", action.Network.Name, "saved network configuration changed")
		}
	}
	for _, action := range plan.machines {
		resolved := request.Machines[action.Name]
		current, err := s.Store.Resolve(ctx, action.Name)
		if action.Action == ActionCreate {
			if errors.Is(err, identifier.ErrNotFound) {
				continue
			}
			if err != nil {
				return err
			}
			return stalePlan("machine", action.Name, "the planned identity is no longer absent")
		}
		if err != nil {
			return err
		}
		if current.ID != action.ID || current.Stack != plan.target.StackName || current.State != action.CurrentState {
			return stalePlan("machine", action.Name, "saved identity, ownership, or lifecycle state changed")
		}
		if _, different := machinespec.FirstMachineDifference(resolved.Spec, current); different {
			return stalePlan("machine", action.Name, "saved machine configuration changed")
		}
	}
	return nil
}

func (s StackService) validateStopSnapshot(ctx context.Context, plan Plan) error {
	if s.Store == nil {
		return invalidPlan("stack store is unavailable")
	}
	for _, action := range plan.machines {
		current, err := s.Store.Resolve(ctx, action.Name)
		if action.ID == "" {
			if errors.Is(err, identifier.ErrNotFound) {
				continue
			}
			if err != nil {
				return err
			}
			return stalePlan("machine", action.Name, "a previously absent machine appeared")
		}
		if err != nil {
			return err
		}
		if current.ID != action.ID || current.Stack != plan.target.StackName || current.State != action.CurrentState {
			return stalePlan("machine", action.Name, "saved identity, ownership, or lifecycle state changed")
		}
	}
	return nil
}

func (s StackService) validateDownSnapshot(ctx context.Context, plan Plan) error {
	if s.Store == nil {
		return invalidPlan("stack store is unavailable")
	}
	machines, err := s.Store.List(ctx)
	if err != nil {
		return err
	}
	networks, err := s.Store.ListNetworks(ctx)
	if err != nil {
		return err
	}
	plannedMachines := make(map[string]MachineAction, len(plan.machines))
	for _, action := range plan.machines {
		plannedMachines[action.Name] = action
	}
	plannedNetworks := make(map[string]NetworkAction, len(plan.networks))
	for _, action := range plan.networks {
		plannedNetworks[action.Network.Name] = action
	}
	ownedMachines := make(map[string]domain.Machine)
	for _, machine := range machines {
		if machine.Stack != plan.target.StackName {
			continue
		}
		action, ok := plannedMachines[machine.Name]
		if !ok || action.ID != machine.ID || action.CurrentState != machine.State {
			return stalePlan("machine", machine.Name, "owned machine set or lifecycle state changed")
		}
		ownedMachines[machine.Name] = machine
	}
	if len(ownedMachines) != len(plannedMachines) {
		return stalePlan("stack", plan.target.StackName, "an owned machine disappeared")
	}
	ownedNetworks := make(map[string]domain.Network)
	for _, network := range networks {
		if network.Stack != plan.target.StackName {
			continue
		}
		action, ok := plannedNetworks[network.Name]
		if !ok || action.Network != network {
			return stalePlan("network", network.Name, "owned network set or configuration changed")
		}
		ownedNetworks[network.Name] = network
	}
	if len(ownedNetworks) != len(plannedNetworks) {
		return stalePlan("stack", plan.target.StackName, "an owned network disappeared")
	}
	if err := s.validateNetworkDependencies(ctx, ownedMachines, ownedNetworks, machines); err != nil {
		return err
	}
	return nil
}

func (s StackService) validateNetworkDependencies(ctx context.Context, ownedMachines map[string]domain.Machine, ownedNetworks map[string]domain.Network, allMachines []domain.Machine) error {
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
		var attached []string
		for _, machine := range allMachines {
			if _, removed := ownedMachines[machine.Name]; removed {
				continue
			}
			for _, nic := range machine.NICs {
				if nic.NetworkID == network.ID || nic.NetworkName == network.Name {
					attached = append(attached, machine.Name)
					break
				}
			}
		}
		if len(attached) != 0 {
			sort.Strings(attached)
			return &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "network cannot be deleted while machines use it", Fields: []diagnostic.Field{{Label: "network", Value: network.Name}, {Label: "attached machines", Lines: attached}}, Hint: "destroy the attached machines before deleting the network"}
		}
	}
	return nil
}

func orderedOwnedMachines(config Config, owned map[string]domain.Machine) []domain.Machine {
	order, _ := config.VMOrder()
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
	return result
}

func pairUsesNetwork(pair domain.NetworkPair, networkID string) bool {
	for _, segment := range pair.Segments {
		if segment.NetworkID == networkID {
			return true
		}
	}
	return false
}

func validateApply(plan Plan, stackName string, operation Operation) error {
	if !plan.valid || plan.operation != operation || plan.target.StackName == "" || plan.target.StackName != stackName {
		return invalidPlan("plan does not match the stack operation")
	}
	return nil
}

func invalidPlan(problem string) error {
	return &diagnostic.Error{Code: diagnostic.CodeInternal, Summary: "stack lifecycle plan is invalid", Fields: []diagnostic.Field{{Label: "problem", Value: problem}}, Hint: "create a new stack plan before applying it", Cause: ErrInvalidPlan}
}

func stalePlan(resource, name, problem string) error {
	return &diagnostic.Error{
		Code: diagnostic.CodeConflict, Summary: "stack changed after lifecycle planning",
		Fields: []diagnostic.Field{{Label: resource, Value: name}, {Label: "change", Value: problem}},
		Hint:   "inspect the stack and retry the operation", Cause: ErrInvalidPlan,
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
	case machinespec.FieldProfile:
		return "profile"
	case machinespec.FieldProfileDefinition:
		return "profile definition"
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
