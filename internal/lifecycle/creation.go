package lifecycle

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"github.com/awrenn/vm/internal/backend"
	"github.com/awrenn/vm/internal/diagnostic"
	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/guestenv"
	"github.com/awrenn/vm/internal/mutation"
)

type CreationStore interface {
	MachineStore
	Dir() string
	ValidateMachineRegistration(context.Context, domain.Machine) error
	Add(context.Context, domain.Machine) error
	Remove(context.Context, string) (domain.Machine, error)
}

type DiskPreparer interface {
	Clone(context.Context, domain.Image, string) (string, error)
}

type CreationRequest struct {
	Machine      domain.Machine
	Image        *domain.Image
	Start        bool
	StartOptions backend.StartOptions
}

type CreationTarget struct {
	MachineID   string
	ImageID     string
	ResultState domain.MachineState
}

type CreationPlan struct {
	valid          bool
	operation      Operation
	target         CreationTarget
	prerequisites  []Prerequisite
	steps          []Step
	compensations  []Compensation
	reconciliation ReconciliationPolicy
	startPlan      Plan
}

func (p CreationPlan) Operation() Operation   { return p.operation }
func (p CreationPlan) Target() CreationTarget { return p.target }

func (p CreationPlan) Resource() mutation.ResourceRef {
	return mutation.ResourceRef{Kind: mutation.ResourceMachine, ID: p.target.MachineID}
}

func (p CreationPlan) Prerequisites() []Prerequisite {
	return append([]Prerequisite(nil), p.prerequisites...)
}

func (p CreationPlan) Steps() []Step {
	return append([]Step(nil), p.steps...)
}

func (p CreationPlan) Compensations() []Compensation {
	result := make([]Compensation, len(p.compensations))
	for index, compensation := range p.compensations {
		result[index] = compensation
		result[index].Steps = append([]Step(nil), compensation.Steps...)
	}
	return result
}

func (p CreationPlan) Reconciliation() ReconciliationPolicy { return p.reconciliation }

func (p CreationPlan) hasStep(want Step) bool {
	for _, step := range p.steps {
		if step == want {
			return true
		}
	}
	return false
}

type creationService struct {
	store     CreationStore
	disk      DiskPreparer
	lifecycle transitionService

	createConfigDrive func(string, string, map[string]string) (string, error)
	removeStorage     func(string) error
}

func newCreationService(store CreationStore, disk DiskPreparer, runtime transitionService) creationService {
	runtime.Store = store
	return creationService{
		store: store, disk: disk, lifecycle: runtime,
		createConfigDrive: guestenv.CreateConfigDrive,
		removeStorage:     os.RemoveAll,
	}
}

func (s creationService) PlanCreation(ctx context.Context, request CreationRequest) (CreationPlan, error) {
	if err := s.validateRequest(request); err != nil {
		return CreationPlan{}, err
	}
	if err := s.store.ValidateMachineRegistration(ctx, request.Machine); err != nil {
		return CreationPlan{}, err
	}

	operation := OperationCreate
	resultState := domain.MachineStopped
	if request.Start {
		operation = OperationRun
		resultState = domain.MachineRunning
	}
	plan := CreationPlan{
		valid:     true,
		operation: operation,
		target: CreationTarget{
			MachineID: request.Machine.ID, ResultState: resultState,
		},
		prerequisites: []Prerequisite{
			PrerequisiteMachineConfigurationValid,
			PrerequisiteCatalogConflictsAbsent,
		},
		reconciliation: ReconciliationNone,
	}
	if request.Image != nil {
		plan.target.ImageID = request.Image.ID
		plan.prerequisites = append(plan.prerequisites, PrerequisiteImageResolved)
		plan.steps = append(plan.steps, StepPrepareMachineDisk)
		plan.compensations = append(plan.compensations, Compensation{
			FailureStep: StepPrepareMachineDisk,
			Steps:       []Step{StepRemoveMachineStorage},
		})
		if len(request.Machine.Env) != 0 {
			plan.steps = append(plan.steps, StepPrepareConfigDrive)
			plan.compensations = append(plan.compensations, Compensation{
				FailureStep: StepPrepareConfigDrive,
				Steps:       []Step{StepRemoveMachineStorage},
			})
		}
	}
	plan.steps = append(plan.steps, StepRegisterMachine)
	if request.Image != nil {
		plan.compensations = append(plan.compensations, Compensation{
			FailureStep: StepRegisterMachine,
			Steps:       []Step{StepRemoveMachineStorage},
		})
	}
	if request.Start {
		if err := s.store.VerifyMachineImage(ctx, request.Machine); err != nil {
			return CreationPlan{}, err
		}
		plan.prerequisites = append(plan.prerequisites, PrerequisiteBackingImageHealthy)
		plan.startPlan = s.lifecycle.planStart(request.Machine, request.StartOptions)
		plan.steps = append(plan.steps, plan.startPlan.steps...)
		plan.compensations = append(plan.compensations, creationStartCompensations(plan.startPlan)...)
		plan.reconciliation = plan.startPlan.reconciliation
	}
	return plan, nil
}

func (s creationService) ApplyCreation(ctx context.Context, plan CreationPlan, request CreationRequest) (domain.Machine, error) {
	if err := s.validateRequest(request); err != nil {
		return domain.Machine{}, err
	}
	if err := validateCreationPlan(plan, request); err != nil {
		return domain.Machine{}, err
	}
	if err := s.store.ValidateMachineRegistration(ctx, request.Machine); err != nil {
		return domain.Machine{}, err
	}

	machine := request.Machine
	machineDir := ""
	if plan.hasStep(StepPrepareMachineDisk) {
		machineDir = filepath.Join(s.store.Dir(), "machines", machine.ID)
		diskPath, err := s.disk.Clone(ctx, *request.Image, machineDir)
		if err != nil {
			return domain.Machine{}, s.withStorageCleanup(machine, machineDir, "prepare machine disk", err)
		}
		machine.DiskPath = diskPath
	}
	if plan.hasStep(StepPrepareConfigDrive) {
		configDrivePath, err := s.createConfigDrive(machineDir, machine.ID, machine.Env)
		if err != nil {
			return domain.Machine{}, s.withStorageCleanup(machine, machineDir, "prepare config drive", err)
		}
		machine.ConfigDrivePath = configDrivePath
	}
	if err := s.store.Add(ctx, machine); err != nil {
		if machineDir == "" {
			return domain.Machine{}, err
		}
		return domain.Machine{}, s.withStorageCleanup(machine, machineDir, "register machine", err)
	}
	if !request.Start {
		return machine, nil
	}

	running, err := s.lifecycle.Apply(ctx, plan.startPlan)
	if err == nil {
		return running, nil
	}
	if errors.Is(err, ErrRuntimeStateDisagreement) {
		return domain.Machine{}, err
	}
	registrationRemoved, cleanupErrs := s.removeRegistration(context.WithoutCancel(ctx), machine)
	if registrationRemoved && machineDir != "" {
		cleanupErrs = append(cleanupErrs, s.removeMachineStorage(machine.ID, machineDir))
	}
	return domain.Machine{}, creationCleanupError(machine, "start machine", err, cleanupErrs...)
}

func (s creationService) validateRequest(request CreationRequest) error {
	if s.store == nil {
		return invalidCreationPlan("machine store is unavailable")
	}
	if request.Machine.ID == "" {
		return invalidCreationPlan("machine ID is empty")
	}
	if request.Machine.Name == "" {
		return invalidCreationPlan("machine name is empty")
	}
	if request.Machine.State != domain.MachineStopped || request.Machine.Runtime != nil {
		return invalidCreationPlan("machine does not describe a stopped registration")
	}
	if request.Machine.DiskPath != "" || request.Machine.ConfigDrivePath != "" {
		return invalidCreationPlan("prepared storage paths are already populated")
	}
	if request.Image == nil && request.Machine.BackingImageID != "" {
		return invalidCreationPlan("machine backing image is unresolved")
	}
	if request.Image != nil && (request.Machine.Image != request.Image.Tag ||
		request.Machine.BackingImageID != request.Image.ID ||
		request.Machine.BackingImageHash != request.Image.Hash) {
		return invalidCreationPlan("resolved image does not match the machine registration")
	}
	if request.Image != nil && s.disk == nil {
		return invalidCreationPlan("disk preparer is unavailable")
	}
	if request.Image != nil && s.removeStorage == nil {
		return invalidCreationPlan("machine storage cleanup is unavailable")
	}
	if request.Image != nil && len(request.Machine.Env) != 0 && s.createConfigDrive == nil {
		return invalidCreationPlan("config drive preparer is unavailable")
	}
	if request.Start && request.Image == nil {
		return invalidCreationPlan("run requires a resolved image")
	}
	if request.Start && s.lifecycle.Backend == nil {
		return invalidCreationPlan("machine runtime is unavailable")
	}
	if err := guestenv.Validate(request.Machine.Env); err != nil {
		return err
	}
	return nil
}

func validateCreationPlan(plan CreationPlan, request CreationRequest) error {
	operation := OperationCreate
	resultState := domain.MachineStopped
	if request.Start {
		operation = OperationRun
		resultState = domain.MachineRunning
	}
	imageID := ""
	if request.Image != nil {
		imageID = request.Image.ID
	}
	if !plan.valid || plan.operation != operation || plan.target.MachineID != request.Machine.ID ||
		plan.target.ImageID != imageID || plan.target.ResultState != resultState ||
		plan.hasStep(StepPrepareMachineDisk) != (request.Image != nil) ||
		plan.hasStep(StepPrepareConfigDrive) != (request.Image != nil && len(request.Machine.Env) != 0) ||
		request.Start != plan.startPlan.valid {
		return invalidCreationPlan("plan does not match the resolved creation request")
	}
	if request.Start && (plan.startPlan.operation != OperationStart ||
		plan.startPlan.target != (Target{MachineID: request.Machine.ID, CurrentState: domain.MachineStopped, ResultState: domain.MachineRunning}) ||
		plan.startPlan.startOptions != request.StartOptions) {
		return invalidCreationPlan("start plan does not match the resolved creation request")
	}
	return nil
}

func creationStartCompensations(startPlan Plan) []Compensation {
	cleanup := []Step{StepRemoveMachineRegistration, StepRemoveMachineStorage}
	result := make([]Compensation, 0, len(startPlan.steps))
	for _, failureStep := range startPlan.steps {
		steps := make([]Step, 0, len(cleanup)+2)
		for _, compensation := range startPlan.compensations {
			if compensation.FailureStep == failureStep {
				steps = append(steps, compensation.Steps...)
			}
		}
		steps = append(steps, cleanup...)
		result = append(result, Compensation{FailureStep: failureStep, Steps: steps})
	}
	return result
}

func (s creationService) withStorageCleanup(machine domain.Machine, machineDir, stage string, primary error) error {
	return creationCleanupError(machine, stage, primary, s.removeMachineStorage(machine.ID, machineDir))
}

func (s creationService) removeMachineStorage(machineID, machineDir string) error {
	if machineDir == "" {
		return nil
	}
	if err := s.removeStorage(machineDir); err != nil {
		return &diagnostic.Error{
			Code: diagnostic.CodeUnavailable, Summary: "machine storage could not be removed",
			Fields: []diagnostic.Field{{Label: "machine", Value: machineID}, {Label: "expected path", Value: machineDir}},
			Hint:   "inspect the machine storage directory before retrying", Cause: err,
		}
	}
	return nil
}

func (s creationService) removeRegistration(ctx context.Context, machine domain.Machine) (bool, []error) {
	var cleanupErrs []error
	if len(machine.Publications) != 0 {
		if _, err := s.store.Update(ctx, machine.ID, func(current *domain.Machine) error {
			current.Publications = nil
			return nil
		}); err != nil {
			cleanupErrs = append(cleanupErrs, err)
		}
	}
	if _, err := s.store.Remove(ctx, machine.ID); err != nil {
		cleanupErrs = append(cleanupErrs, err)
		return false, cleanupErrs
	}
	return true, cleanupErrs
}

func creationCleanupError(machine domain.Machine, stage string, primary error, cleanupErrs ...error) error {
	related := cleanupErrs[:0]
	for _, err := range cleanupErrs {
		if err != nil {
			related = append(related, err)
		}
	}
	if len(related) == 0 {
		return primary
	}
	return &diagnostic.Error{
		Code: diagnostic.CodeInternal, Summary: "machine creation failed and cleanup was incomplete",
		Fields: []diagnostic.Field{
			{Label: "machine", Value: machine.Name},
			{Label: "failed stage", Value: stage},
			{Label: "recovery", Value: "machine registration or storage was preserved for inspection"},
		},
		Hint:  "inspect saved machine state and its storage directory before retrying",
		Cause: primary, Related: related,
	}
}

func invalidCreationPlan(problem string) error {
	return &diagnostic.Error{
		Code: diagnostic.CodeInternal, Summary: "machine creation plan is invalid",
		Fields: []diagnostic.Field{{Label: "problem", Value: problem}},
		Hint:   "retry the operation", Cause: ErrInvalidPlan,
	}
}
