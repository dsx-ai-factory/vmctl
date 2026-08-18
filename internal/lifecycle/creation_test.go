package lifecycle

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/awrenn/vm/internal/backend"
	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/state"
)

type creationMemoryStore struct {
	dir       string
	machines  map[string]domain.Machine
	events    *[]string
	addErr    error
	removeErr error
}

func newCreationMemoryStore(dir string, events *[]string) *creationMemoryStore {
	return &creationMemoryStore{dir: dir, machines: make(map[string]domain.Machine), events: events}
}

func (s *creationMemoryStore) Dir() string { return s.dir }

func (s *creationMemoryStore) ValidateMachineRegistration(context.Context, domain.Machine) error {
	return nil
}

func (s *creationMemoryStore) Add(_ context.Context, machine domain.Machine) error {
	*s.events = append(*s.events, "register-machine")
	if s.addErr != nil {
		return s.addErr
	}
	s.machines[machine.ID] = machine
	return nil
}

func (s *creationMemoryStore) Resolve(_ context.Context, target string) (domain.Machine, error) {
	machine, ok := s.machines[target]
	if !ok {
		return domain.Machine{}, errors.New("machine not found")
	}
	return machine, nil
}

func (*creationMemoryStore) VerifyMachineImage(context.Context, domain.Machine) error { return nil }

func (s *creationMemoryStore) Update(_ context.Context, target string, update func(*domain.Machine) error) (domain.Machine, error) {
	*s.events = append(*s.events, "save-machine")
	machine, ok := s.machines[target]
	if !ok {
		return domain.Machine{}, errors.New("machine not found")
	}
	if err := update(&machine); err != nil {
		return domain.Machine{}, err
	}
	s.machines[target] = machine
	return machine, nil
}

func (s *creationMemoryStore) Remove(_ context.Context, target string) (domain.Machine, error) {
	*s.events = append(*s.events, "remove-machine-registration")
	if s.removeErr != nil {
		return domain.Machine{}, s.removeErr
	}
	machine, ok := s.machines[target]
	if !ok {
		return domain.Machine{}, errors.New("machine not found")
	}
	delete(s.machines, target)
	return machine, nil
}

type creationDisk struct {
	events *[]string
	path   string
	err    error
}

func (d creationDisk) Clone(context.Context, domain.Image, string) (string, error) {
	*d.events = append(*d.events, "prepare-machine-disk")
	return d.path, d.err
}

type creationBackend struct {
	events   *[]string
	options  backend.StartOptions
	startErr error
}

func (b *creationBackend) Start(_ context.Context, _ domain.Machine, _ domain.NetworkAttachment, options backend.StartOptions) (*domain.Runtime, error) {
	*b.events = append(*b.events, "start-runtime")
	b.options = options
	return &domain.Runtime{QMPPath: "/runtime/qmp"}, b.startErr
}

func (*creationBackend) Stop(context.Context, domain.Machine) error     { return nil }
func (*creationBackend) Kill(context.Context, domain.Machine) error     { return nil }
func (*creationBackend) Freeze(context.Context, domain.Machine) error   { return nil }
func (*creationBackend) Unfreeze(context.Context, domain.Machine) error { return nil }

func creationRequest(start bool) CreationRequest {
	image := &domain.Image{ID: "image-id", Tag: "base", Format: "qcow2", DiskPath: "/images/base.qcow2"}
	return CreationRequest{
		Machine: domain.Machine{
			ID: "machine-id", Name: "node", Image: image.Tag, BackingImageID: image.ID,
			CPUs: 2, MemoryMiB: 1024, Env: map[string]string{"TOKEN": "guest-secret"},
			State: domain.MachineStopped,
		},
		Image: image, Start: start,
		StartOptions: backend.StartOptions{WaitForCloudInit: true},
	}
}

func newTestCreationService(t *testing.T, events *[]string, runtime *creationBackend) (creationService, *creationMemoryStore) {
	t.Helper()
	store := newCreationMemoryStore(t.TempDir(), events)
	service := newCreationService(store, creationDisk{events: events, path: "/machines/node/disk.qcow2"}, transitionService{Backend: runtime})
	service.createConfigDrive = func(_, _ string, _ map[string]string) (string, error) {
		*events = append(*events, "prepare-config-drive")
		return "/machines/node/config-drive.img", nil
	}
	service.removeStorage = func(string) error {
		*events = append(*events, "remove-machine-storage")
		return nil
	}
	return service, store
}

func TestPlanCreationDescribesResolvedEffectsWithoutGuestEnvironment(t *testing.T) {
	var events []string
	runtime := &creationBackend{events: &events}
	service, _ := newTestCreationService(t, &events, runtime)
	service.lifecycle.Network = orderedNetwork{events: &events}
	plan, err := service.PlanCreation(t.Context(), creationRequest(true))
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 0 {
		t.Fatalf("planning caused effects: %#v", events)
	}
	if plan.Operation() != OperationRun || plan.Target() != (CreationTarget{MachineID: "machine-id", ImageID: "image-id", ResultState: domain.MachineRunning}) {
		t.Fatalf("operation/target = %q/%#v", plan.Operation(), plan.Target())
	}
	wantPrerequisites := []Prerequisite{
		PrerequisiteMachineConfigurationValid,
		PrerequisiteCatalogConflictsAbsent,
		PrerequisiteImageResolved,
		PrerequisiteBackingImageHealthy,
	}
	wantSteps := []Step{StepPrepareMachineDisk, StepPrepareConfigDrive, StepRegisterMachine, StepPrepareNetwork, StepStartRuntime, StepSaveRunningState}
	wantCompensations := []Compensation{
		{FailureStep: StepPrepareMachineDisk, Steps: []Step{StepRemoveMachineStorage}},
		{FailureStep: StepPrepareConfigDrive, Steps: []Step{StepRemoveMachineStorage}},
		{FailureStep: StepRegisterMachine, Steps: []Step{StepRemoveMachineStorage}},
		{FailureStep: StepPrepareNetwork, Steps: []Step{StepRemoveMachineRegistration, StepRemoveMachineStorage}},
		{FailureStep: StepStartRuntime, Steps: []Step{StepReleaseNetwork, StepRemoveMachineRegistration, StepRemoveMachineStorage}},
		{FailureStep: StepSaveRunningState, Steps: []Step{StepStopRuntime, StepReleaseNetwork, StepRemoveMachineRegistration, StepRemoveMachineStorage}},
	}
	if !reflect.DeepEqual(plan.Prerequisites(), wantPrerequisites) || !reflect.DeepEqual(plan.Steps(), wantSteps) || !reflect.DeepEqual(plan.Compensations(), wantCompensations) {
		t.Fatalf("plan = prerequisites %#v, steps %#v, compensations %#v", plan.Prerequisites(), plan.Steps(), plan.Compensations())
	}
	if plan.Reconciliation() != ReconciliationInspectRuntime {
		t.Fatalf("reconciliation = %q", plan.Reconciliation())
	}
	if strings.Contains(fmt.Sprintf("%#v", plan), "guest-secret") {
		t.Fatal("creation plan retained a guest environment value")
	}

	steps := plan.Steps()
	steps[0] = StepStopRuntime
	compensations := plan.Compensations()
	compensations[0].Steps[0] = StepStopRuntime
	if !reflect.DeepEqual(plan.Steps(), wantSteps) || !reflect.DeepEqual(plan.Compensations(), wantCompensations) {
		t.Fatal("creation plan accessors exposed mutable plan storage")
	}
}

func TestPlanStoppedCreationWithoutImageOnlyRegistersMachine(t *testing.T) {
	var events []string
	runtime := &creationBackend{events: &events}
	service, _ := newTestCreationService(t, &events, runtime)
	request := creationRequest(false)
	request.Image = nil
	request.Machine.Image = ""
	request.Machine.BackingImageID = ""
	request.Machine.Env = nil
	plan, err := service.PlanCreation(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Operation() != OperationCreate || plan.Target() != (CreationTarget{MachineID: "machine-id", ResultState: domain.MachineStopped}) {
		t.Fatalf("operation/target = %q/%#v", plan.Operation(), plan.Target())
	}
	if want := []Prerequisite{PrerequisiteMachineConfigurationValid, PrerequisiteCatalogConflictsAbsent}; !reflect.DeepEqual(plan.Prerequisites(), want) {
		t.Fatalf("prerequisites = %#v, want %#v", plan.Prerequisites(), want)
	}
	if want := []Step{StepRegisterMachine}; !reflect.DeepEqual(plan.Steps(), want) {
		t.Fatalf("steps = %#v, want %#v", plan.Steps(), want)
	}
	if len(plan.Compensations()) != 0 || plan.Reconciliation() != ReconciliationNone || len(events) != 0 {
		t.Fatalf("plan = compensations %#v, reconciliation %q, events %#v", plan.Compensations(), plan.Reconciliation(), events)
	}
}

func TestPlanCreationRejectsCatalogConflictBeforeStoragePreparation(t *testing.T) {
	store := state.New(t.TempDir())
	if err := store.Add(t.Context(), domain.Machine{ID: "existing-id", Name: "node", State: domain.MachineStopped}); err != nil {
		t.Fatal(err)
	}
	var events []string
	runtime := &creationBackend{events: &events}
	service := newCreationService(store, creationDisk{events: &events}, transitionService{Backend: runtime})
	_, err := service.PlanCreation(t.Context(), creationRequest(false))
	if !errors.Is(err, state.ErrNameExists) {
		t.Fatalf("PlanCreation error = %v, want name conflict", err)
	}
	if len(events) != 0 {
		t.Fatalf("conflicting plan prepared storage: %#v", events)
	}
}

func TestApplyCreationRunsEffectsInPlannedOrder(t *testing.T) {
	var events []string
	runtime := &creationBackend{events: &events}
	service, store := newTestCreationService(t, &events, runtime)
	request := creationRequest(true)
	plan, err := service.PlanCreation(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	running, err := service.ApplyCreation(t.Context(), plan, request)
	if err != nil {
		t.Fatal(err)
	}
	wantEvents := []string{"prepare-machine-disk", "prepare-config-drive", "register-machine", "start-runtime", "save-machine"}
	if !reflect.DeepEqual(events, wantEvents) {
		t.Fatalf("events = %#v, want %#v", events, wantEvents)
	}
	if running.State != domain.MachineRunning || running.DiskPath == "" || running.ConfigDrivePath == "" {
		t.Fatalf("running machine = %#v", running)
	}
	if !runtime.options.WaitForCloudInit {
		t.Fatal("creation did not pass start options to lifecycle application")
	}
	if stored := store.machines[request.Machine.ID]; stored.State != domain.MachineRunning {
		t.Fatalf("stored machine = %#v", stored)
	}
}

func TestApplyCreationRejectsMismatchedPlanBeforeEffects(t *testing.T) {
	var events []string
	runtime := &creationBackend{events: &events}
	service, _ := newTestCreationService(t, &events, runtime)
	request := creationRequest(false)
	plan, err := service.PlanCreation(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	request.Machine.ID = "different-machine"
	_, err = service.ApplyCreation(t.Context(), plan, request)
	if !errors.Is(err, ErrInvalidPlan) {
		t.Fatalf("ApplyCreation error = %v, want invalid plan", err)
	}
	if len(events) != 0 {
		t.Fatalf("mismatched plan caused effects: %#v", events)
	}
}

func TestApplyCreationCleansPartialStorageAfterDiskFailure(t *testing.T) {
	var events []string
	runtime := &creationBackend{events: &events}
	service, store := newTestCreationService(t, &events, runtime)
	diskErr := errors.New("clone failed")
	service.disk = creationDisk{events: &events, err: diskErr}
	request := creationRequest(false)
	plan, err := service.PlanCreation(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	_, err = service.ApplyCreation(t.Context(), plan, request)
	if !errors.Is(err, diskErr) {
		t.Fatalf("ApplyCreation error = %v, want disk failure", err)
	}
	wantEvents := []string{"prepare-machine-disk", "remove-machine-storage"}
	if !reflect.DeepEqual(events, wantEvents) {
		t.Fatalf("events = %#v, want %#v", events, wantEvents)
	}
	if len(store.machines) != 0 {
		t.Fatalf("disk failure registered machines: %#v", store.machines)
	}
}

func TestApplyCreationCompensatesStartFailureInReverseOrder(t *testing.T) {
	var events []string
	startErr := errors.New("start failed")
	runtime := &creationBackend{events: &events, startErr: startErr}
	service, store := newTestCreationService(t, &events, runtime)
	request := creationRequest(true)
	request.Machine.Env = nil
	plan, err := service.PlanCreation(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	_, err = service.ApplyCreation(t.Context(), plan, request)
	if !errors.Is(err, startErr) {
		t.Fatalf("ApplyCreation error = %v, want start failure", err)
	}
	wantEvents := []string{"prepare-machine-disk", "register-machine", "start-runtime", "remove-machine-registration", "remove-machine-storage"}
	if !reflect.DeepEqual(events, wantEvents) {
		t.Fatalf("events = %#v, want %#v", events, wantEvents)
	}
	if len(store.machines) != 0 {
		t.Fatalf("start failure left registered machines: %#v", store.machines)
	}
}

func TestApplyCreationRetainsCleanupFailuresAsRelatedCauses(t *testing.T) {
	var events []string
	startErr := errors.New("start failed")
	removeErr := errors.New("registration cleanup failed")
	runtime := &creationBackend{events: &events, startErr: startErr}
	service, store := newTestCreationService(t, &events, runtime)
	store.removeErr = removeErr
	request := creationRequest(true)
	request.Machine.Env = nil
	plan, err := service.PlanCreation(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	_, err = service.ApplyCreation(t.Context(), plan, request)
	for _, want := range []error{startErr, removeErr} {
		if !errors.Is(err, want) {
			t.Fatalf("ApplyCreation error does not retain %q: %v", want, err)
		}
	}
	want := "machine creation failed and cleanup was incomplete\n" +
		"  machine: node\n" +
		"  failed stage: start machine\n" +
		"  recovery: machine registration or storage was preserved for inspection\n" +
		"  hint: inspect saved machine state and its storage directory before retrying"
	if err.Error() != want {
		t.Fatalf("ApplyCreation error = %q, want %q", err, want)
	}
	for _, event := range events {
		if event == "remove-machine-storage" {
			t.Fatalf("registration cleanup failure removed recoverable storage: %#v", events)
		}
	}
}

func TestApplyCreationRetainsStorageCleanupFailureAfterRegistrationRemoval(t *testing.T) {
	var events []string
	startErr := errors.New("start failed")
	storageErr := errors.New("storage cleanup failed")
	runtime := &creationBackend{events: &events, startErr: startErr}
	service, _ := newTestCreationService(t, &events, runtime)
	service.removeStorage = func(string) error {
		events = append(events, "remove-machine-storage")
		return storageErr
	}
	request := creationRequest(true)
	request.Machine.Env = nil
	plan, err := service.PlanCreation(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	_, err = service.ApplyCreation(t.Context(), plan, request)
	for _, want := range []error{startErr, storageErr} {
		if !errors.Is(err, want) {
			t.Fatalf("ApplyCreation error does not retain %q: %v", want, err)
		}
	}
}

func TestApplyCreationPreservesRegistrationAndStorageOnRuntimeDisagreement(t *testing.T) {
	var events []string
	startErr := errors.New("start failed")
	releaseErr := errors.New("network release failed")
	runtime := &creationBackend{events: &events, startErr: startErr}
	service, store := newTestCreationService(t, &events, runtime)
	service.lifecycle.Network = orderedNetwork{events: &events, releaseErr: releaseErr}
	request := creationRequest(true)
	request.Machine.Env = nil
	plan, err := service.PlanCreation(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	_, err = service.ApplyCreation(t.Context(), plan, request)
	for _, want := range []error{startErr, releaseErr, ErrRuntimeStateDisagreement} {
		if !errors.Is(err, want) {
			t.Fatalf("ApplyCreation error does not retain %q: %v", want, err)
		}
	}
	if _, exists := store.machines[request.Machine.ID]; !exists {
		t.Fatal("runtime disagreement removed the machine registration")
	}
	for _, event := range events {
		if event == "remove-machine-registration" || event == "remove-machine-storage" {
			t.Fatalf("runtime disagreement performed unsafe outer cleanup: %#v", events)
		}
	}
}
