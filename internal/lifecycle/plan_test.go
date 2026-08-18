package lifecycle

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/awrenn/vm/internal/backend"
	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/state"
)

func TestStartPlanDescribesOrderedMutationWithoutMachineConfiguration(t *testing.T) {
	store := state.New(t.TempDir())
	machine := domain.Machine{
		ID: "machine-id", Name: "node", State: domain.MachineStopped,
		Env: map[string]string{"TOKEN": "sensitive-plan-test-value"},
	}
	if err := store.Add(t.Context(), machine); err != nil {
		t.Fatal(err)
	}
	plan, err := (transitionService{Store: store, Network: fakeNetwork{}}).PlanStart(t.Context(),
		"node", backend.StartOptions{WaitForCloudInit: true})

	if err != nil {
		t.Fatal(err)
	}
	if plan.Operation() != OperationStart {
		t.Fatalf("operation = %q, want %q", plan.Operation(), OperationStart)
	}
	wantTarget := Target{MachineID: machine.ID, CurrentState: domain.MachineStopped, ResultState: domain.MachineRunning}
	if plan.Target() != wantTarget {
		t.Fatalf("target = %#v, want %#v", plan.Target(), wantTarget)
	}
	wantPrerequisites := []Prerequisite{PrerequisiteMachineState, PrerequisiteBackingImageHealthy}
	if !reflect.DeepEqual(plan.Prerequisites(), wantPrerequisites) {
		t.Fatalf("prerequisites = %#v, want %#v", plan.Prerequisites(), wantPrerequisites)
	}
	wantSteps := []Step{StepPrepareNetwork, StepStartRuntime, StepSaveRunningState}
	if !reflect.DeepEqual(plan.Steps(), wantSteps) {
		t.Fatalf("steps = %#v, want %#v", plan.Steps(), wantSteps)
	}
	wantCompensations := []Compensation{
		{FailureStep: StepStartRuntime, Steps: []Step{StepReleaseNetwork}},
		{FailureStep: StepSaveRunningState, Steps: []Step{StepStopRuntime, StepReleaseNetwork}},
	}
	if !reflect.DeepEqual(plan.Compensations(), wantCompensations) {
		t.Fatalf("compensations = %#v, want %#v", plan.Compensations(), wantCompensations)
	}
	if plan.Reconciliation() != ReconciliationInspectRuntime {
		t.Fatalf("reconciliation = %q, want %q", plan.Reconciliation(), ReconciliationInspectRuntime)
	}
	if !plan.StartOptions().WaitForCloudInit {
		t.Fatal("start plan did not retain WaitForCloudInit")
	}
	if strings.Contains(fmt.Sprintf("%#v", plan), "sensitive-plan-test-value") {
		t.Fatal("plan retained a guest environment value")
	}

	steps := plan.Steps()
	steps[0] = StepKillRuntime
	compensations := plan.Compensations()
	compensations[0].Steps[0] = StepKillRuntime
	if !reflect.DeepEqual(plan.Steps(), wantSteps) || !reflect.DeepEqual(plan.Compensations(), wantCompensations) {
		t.Fatal("plan accessors exposed mutable internal slices")
	}
}

func TestLifecyclePlansDescribeEachTransition(t *testing.T) {
	tests := []struct {
		name      string
		state     domain.MachineState
		operation Operation
		plan      func(transitionService) (Plan, error)
		steps     []Step
		result    domain.MachineState
	}{
		{name: "stop running", state: domain.MachineRunning, operation: OperationStop,
			plan:  func(service transitionService) (Plan, error) { return service.PlanStop(t.Context(), "node") },
			steps: []Step{StepStopRuntime, StepReleaseNetwork, StepSaveStoppedState}, result: domain.MachineStopped},
		{name: "stop frozen", state: domain.MachineFrozen, operation: OperationStop,
			plan:  func(service transitionService) (Plan, error) { return service.PlanStop(t.Context(), "node") },
			steps: []Step{StepResumeRuntime, StepStopRuntime, StepReleaseNetwork, StepSaveStoppedState}, result: domain.MachineStopped},
		{name: "kill frozen", state: domain.MachineFrozen, operation: OperationKill,
			plan:  func(service transitionService) (Plan, error) { return service.PlanKill(t.Context(), "node") },
			steps: []Step{StepKillRuntime, StepReleaseNetwork, StepSaveStoppedState}, result: domain.MachineStopped},
		{name: "freeze", state: domain.MachineRunning, operation: OperationFreeze,
			plan:  func(service transitionService) (Plan, error) { return service.PlanFreeze(t.Context(), "node") },
			steps: []Step{StepFreezeRuntime, StepSaveFrozenState}, result: domain.MachineFrozen},
		{name: "unfreeze", state: domain.MachineFrozen, operation: OperationUnfreeze,
			plan:  func(service transitionService) (Plan, error) { return service.PlanUnfreeze(t.Context(), "node") },
			steps: []Step{StepResumeRuntime, StepSaveRunningState}, result: domain.MachineRunning},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			store := state.New(t.TempDir())
			if err := store.Add(t.Context(), domain.Machine{ID: "machine-id", Name: "node", State: test.state}); err != nil {
				t.Fatal(err)
			}
			plan, err := test.plan(transitionService{Store: store, Network: fakeNetwork{}})
			if err != nil {
				t.Fatal(err)
			}
			if plan.Operation() != test.operation || plan.Target().CurrentState != test.state || plan.Target().ResultState != test.result {
				t.Fatalf("plan = operation %q, target %#v", plan.Operation(), plan.Target())
			}
			if !reflect.DeepEqual(plan.Steps(), test.steps) {
				t.Fatalf("steps = %#v, want %#v", plan.Steps(), test.steps)
			}
		})
	}
}

func TestApplyRejectsStalePlanBeforeRuntimeMutation(t *testing.T) {
	store := state.New(t.TempDir())
	if err := store.Add(t.Context(), domain.Machine{ID: "machine-id", Name: "node", State: domain.MachineRunning}); err != nil {
		t.Fatal(err)
	}
	runtime := &fakeBackend{}
	service := transitionService{Store: store, Backend: runtime}
	plan, err := service.PlanFreeze(t.Context(), "node")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Update(t.Context(), "node", func(machine *domain.Machine) error {
		machine.State = domain.MachineFrozen
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	_, err = service.Apply(t.Context(), plan)
	if !errors.Is(err, ErrInvalidState) {
		t.Fatalf("Apply error = %v, want ErrInvalidState", err)
	}
	if len(runtime.commands) != 0 {
		t.Fatalf("runtime commands = %#v, want none", runtime.commands)
	}
}

func TestApplyRejectsUninitializedPlan(t *testing.T) {
	store := state.New(t.TempDir())
	runtime := &fakeBackend{}
	_, err := (transitionService{Store: store, Backend: runtime}).Apply(t.Context(), Plan{})
	if !errors.Is(err, ErrInvalidPlan) {
		t.Fatalf("Apply error = %v, want ErrInvalidPlan", err)
	}
	if len(runtime.commands) != 0 {
		t.Fatalf("runtime commands = %#v, want none", runtime.commands)
	}
}

type catalogFreezeBackend struct {
	*fakeBackend
	store *state.Store
}

func (b catalogFreezeBackend) Freeze(ctx context.Context, machine domain.Machine) error {
	if _, err := b.store.List(ctx); err != nil {
		return err
	}
	return b.fakeBackend.Freeze(ctx, machine)
}

func TestFreezeDoesNotHoldStateTransactionDuringRuntimeMutation(t *testing.T) {
	store := state.New(t.TempDir())
	if err := store.Add(t.Context(), domain.Machine{ID: "machine-id", Name: "node", State: domain.MachineRunning}); err != nil {
		t.Fatal(err)
	}
	service := MachineService{transitions: transitionService{Store: store, Backend: catalogFreezeBackend{fakeBackend: &fakeBackend{}, store: store}}}
	done := make(chan error, 1)
	go func() {
		_, err := service.Freeze(t.Context(), "node")
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Freeze held the state transaction while mutating runtime")
	}
}

type failingUpdateStore struct {
	MachineStore
	err error
}

func (s failingUpdateStore) Update(context.Context, string, func(*domain.Machine) error) (domain.Machine, error) {
	return domain.Machine{}, s.err
}

type orderedBackend struct {
	events   *[]string
	startErr error
	stopErr  error
}

func (b orderedBackend) record(event string) { *b.events = append(*b.events, event) }
func (b orderedBackend) Start(context.Context, domain.Machine, domain.NetworkAttachment, backend.StartOptions) (*domain.Runtime, error) {
	b.record("start-runtime")
	return &domain.Runtime{QMPPath: "/qmp"}, b.startErr
}
func (b orderedBackend) Stop(context.Context, domain.Machine) error {
	b.record("stop-runtime")
	return b.stopErr
}
func (b orderedBackend) Kill(context.Context, domain.Machine) error {
	b.record("kill-runtime")
	return nil
}
func (b orderedBackend) Freeze(context.Context, domain.Machine) error {
	b.record("freeze-runtime")
	return nil
}
func (b orderedBackend) Unfreeze(context.Context, domain.Machine) error {
	b.record("resume-runtime")
	return nil
}

type orderedNetwork struct {
	events     *[]string
	releaseErr error
}

func (n orderedNetwork) Prepare(context.Context, domain.Machine) (domain.NetworkAttachment, error) {
	*n.events = append(*n.events, "prepare-network")
	return domain.NetworkAttachment{}, nil
}
func (n orderedNetwork) Release(context.Context, domain.NetworkAttachment) error {
	*n.events = append(*n.events, "release-network")
	return n.releaseErr
}
func (orderedNetwork) Destroy(context.Context, domain.Network) error { return nil }

func TestStartCompensatesStateFailureInPlannedOrder(t *testing.T) {
	store := state.New(t.TempDir())
	if err := store.Add(t.Context(), domain.Machine{ID: "machine-id", Name: "node", State: domain.MachineStopped}); err != nil {
		t.Fatal(err)
	}
	stateErr := errors.New("save failed")
	var events []string
	transitions := transitionService{
		Store:   failingUpdateStore{MachineStore: store, err: stateErr},
		Backend: orderedBackend{events: &events},
		Network: orderedNetwork{events: &events},
	}
	service := MachineService{transitions: transitions}
	_, err := service.Start(t.Context(), "node")
	if !errors.Is(err, stateErr) {
		t.Fatalf("Start error = %v, want state failure", err)
	}
	wantEvents := []string{"prepare-network", "start-runtime", "stop-runtime", "release-network"}
	if !reflect.DeepEqual(events, wantEvents) {
		t.Fatalf("events = %#v, want %#v", events, wantEvents)
	}
}

func TestStartRetainsCompensationFailuresAsRelatedCauses(t *testing.T) {
	store := state.New(t.TempDir())
	if err := store.Add(t.Context(), domain.Machine{ID: "machine-id", Name: "node", State: domain.MachineStopped}); err != nil {
		t.Fatal(err)
	}
	stateErr := errors.New("save failed")
	stopErr := errors.New("stop failed")
	releaseErr := errors.New("release failed")
	var events []string
	transitions := transitionService{
		Store:   failingUpdateStore{MachineStore: store, err: stateErr},
		Backend: orderedBackend{events: &events, stopErr: stopErr},
		Network: orderedNetwork{events: &events, releaseErr: releaseErr},
	}
	service := MachineService{transitions: transitions}
	_, err := service.Start(t.Context(), "node")
	for _, want := range []error{stateErr, stopErr, releaseErr} {
		if !errors.Is(err, want) {
			t.Fatalf("Start error does not retain %q: %v", want, err)
		}
	}
}

func TestStartRetainsNetworkCleanupFailureAfterRuntimeFailure(t *testing.T) {
	store := state.New(t.TempDir())
	if err := store.Add(t.Context(), domain.Machine{ID: "machine-id", Name: "node", State: domain.MachineStopped}); err != nil {
		t.Fatal(err)
	}
	startErr := errors.New("start failed")
	releaseErr := errors.New("release failed")
	var events []string
	transitions := transitionService{
		Store:   store,
		Backend: orderedBackend{events: &events, startErr: startErr},
		Network: orderedNetwork{events: &events, releaseErr: releaseErr},
	}
	service := MachineService{transitions: transitions}
	_, err := service.Start(t.Context(), "node")
	for _, want := range []error{startErr, releaseErr} {
		if !errors.Is(err, want) {
			t.Fatalf("Start error does not retain %q: %v", want, err)
		}
	}
	wantEvents := []string{"prepare-network", "start-runtime", "release-network"}
	if !reflect.DeepEqual(events, wantEvents) {
		t.Fatalf("events = %#v, want %#v", events, wantEvents)
	}
}

type stopFailureBackend struct {
	*fakeBackend
	err error
}

func (b stopFailureBackend) Stop(context.Context, domain.Machine) error {
	b.commands = append(b.commands, "stop")
	return b.err
}

func TestStopFailureAfterResumingFrozenMachineReportsDisagreement(t *testing.T) {
	store := state.New(t.TempDir())
	if err := store.Add(t.Context(), domain.Machine{ID: "machine-id", Name: "node", State: domain.MachineFrozen}); err != nil {
		t.Fatal(err)
	}
	stopErr := errors.New("stop failed")
	runtime := stopFailureBackend{fakeBackend: &fakeBackend{}, err: stopErr}
	_, err := (MachineService{transitions: transitionService{Store: store, Backend: runtime}}).Stop(t.Context(), "node")
	if !errors.Is(err, stopErr) {
		t.Fatalf("Stop error = %v, want stop failure", err)
	}
	want := "machine runtime and saved state may disagree\n" +
		"  machine: node\n" +
		"  operation: stop\n" +
		"  saved state: frozen\n" +
		"  possible runtime state: running\n" +
		"  hint: run 'vm inspect node' before retrying"
	if err.Error() != want {
		t.Fatalf("Stop error = %q, want %q", err, want)
	}
	if got := join(runtime.commands); got != "unfreeze,stop" {
		t.Fatalf("commands = %q, want %q", got, "unfreeze,stop")
	}
}
