package lifecycle

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"time"

	"github.com/awrenn/vm/internal/diagnostic"
	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/guestenv"
	"github.com/awrenn/vm/internal/identifier"
	"github.com/awrenn/vm/internal/mutation"
	"github.com/awrenn/vm/internal/vsock"
)

var ErrInvalidClonePlan = errors.New("invalid machine clone plan")

type CloneStore interface {
	Dir() string
	Resolve(context.Context, string) (domain.Machine, error)
	ValidateMachineClone(domain.Machine) error
	ValidateMachineRegistration(context.Context, domain.Machine) error
	CloneIf(context.Context, string, domain.Machine, func(domain.Machine) error) (domain.Machine, error)
}

type DiskCopier interface {
	Copy(context.Context, string, string) (string, error)
}

type MachineDisk interface {
	DiskPreparer
	DiskCopier
}

type CloneRequest struct {
	Source string
	Name   string
}

type CloneTarget struct {
	SourceID    string
	SourceName  string
	MachineID   string
	Name        string
	State       domain.MachineState
	StoragePath string
}

type cloneSnapshot struct {
	SourceID    string
	SourceName  string
	State       domain.MachineState
	HasDisk     bool
	HasGuestEnv bool
	Definition  [sha256.Size]byte
}

type ClonePlan struct {
	valid          bool
	operation      Operation
	snapshot       cloneSnapshot
	target         domain.Machine
	storagePath    string
	prerequisites  []Prerequisite
	steps          []Step
	compensations  []Compensation
	reconciliation ReconciliationPolicy
}

func (p ClonePlan) Resource() mutation.ResourceRef {
	return mutation.ResourceRef{Kind: mutation.ResourceMachine, ID: p.target.ID}
}

func (p ClonePlan) Operation() Operation { return p.operation }

func (p ClonePlan) Target() CloneTarget {
	return CloneTarget{
		SourceID: p.snapshot.SourceID, SourceName: p.snapshot.SourceName,
		MachineID: p.target.ID, Name: p.target.Name, State: p.target.State,
		StoragePath: p.storagePath,
	}
}

func (p ClonePlan) Prerequisites() []Prerequisite {
	return append([]Prerequisite(nil), p.prerequisites...)
}

func (p ClonePlan) Steps() []Step { return append([]Step(nil), p.steps...) }

func (p ClonePlan) Compensations() []Compensation {
	result := make([]Compensation, len(p.compensations))
	for index, compensation := range p.compensations {
		result[index] = compensation
		result[index].Steps = append([]Step(nil), compensation.Steps...)
	}
	return result
}

func (p ClonePlan) Reconciliation() ReconciliationPolicy { return p.reconciliation }

func (p ClonePlan) hasStep(want Step) bool {
	for _, step := range p.steps {
		if step == want {
			return true
		}
	}
	return false
}

type cloneService struct {
	store CloneStore
	disk  DiskCopier

	newID             func() (string, error)
	now               func() time.Time
	createConfigDrive func(string, string, map[string]string) (string, error)
	removeStorage     func(string) error
}

func newCloneService(store CloneStore, disk DiskCopier) cloneService {
	return cloneService{
		store: store, disk: disk, newID: identifier.New, now: time.Now,
		createConfigDrive: guestenv.CreateConfigDrive, removeStorage: os.RemoveAll,
	}
}

func (s cloneService) Plan(ctx context.Context, request CloneRequest) (ClonePlan, error) {
	if s.store == nil {
		return ClonePlan{}, invalidClonePlan("machine store is unavailable")
	}
	if request.Source == "" {
		return ClonePlan{}, invalidClonePlan("clone source is empty")
	}
	if request.Name == "" {
		return ClonePlan{}, invalidClonePlan("clone name is empty")
	}
	source, err := s.store.Resolve(ctx, request.Source)
	if err != nil {
		return ClonePlan{}, err
	}
	if err := s.store.ValidateMachineClone(source); err != nil {
		return ClonePlan{}, err
	}
	if source.DiskPath != "" && s.disk == nil {
		return ClonePlan{}, invalidClonePlan("disk copier is unavailable")
	}
	if len(source.Env) != 0 && s.createConfigDrive == nil {
		return ClonePlan{}, invalidClonePlan("config drive preparer is unavailable")
	}
	if (source.DiskPath != "" || len(source.Env) != 0) && s.removeStorage == nil {
		return ClonePlan{}, invalidClonePlan("machine storage cleanup is unavailable")
	}
	idGenerator := s.newID
	if idGenerator == nil {
		idGenerator = identifier.New
	}
	id, err := idGenerator()
	if err != nil {
		return ClonePlan{}, err
	}
	now := s.now
	if now == nil {
		now = time.Now
	}
	target := domain.Machine{
		ID: id, Name: request.Name, VsockCID: vsock.CIDForID(id),
		State: domain.MachineStopped, CreatedAt: now().UTC(),
	}
	if err := s.store.ValidateMachineRegistration(ctx, target); err != nil {
		return ClonePlan{}, err
	}
	storagePath, err := destructionStoragePath(s.store.Dir(), id)
	if err != nil {
		return ClonePlan{}, err
	}
	digest, err := cloneDefinitionDigest(source)
	if err != nil {
		return ClonePlan{}, err
	}
	plan := ClonePlan{
		valid: true, operation: OperationClone, target: target, storagePath: storagePath,
		snapshot: cloneSnapshot{
			SourceID: source.ID, SourceName: source.Name, State: source.State,
			HasDisk: source.DiskPath != "", HasGuestEnv: len(source.Env) != 0, Definition: digest,
		},
		prerequisites:  []Prerequisite{PrerequisiteMachineState, PrerequisiteCatalogConflictsAbsent},
		reconciliation: ReconciliationNone,
	}
	if plan.snapshot.HasDisk {
		plan.steps = append(plan.steps, StepCopyMachineDisk)
	}
	if plan.snapshot.HasGuestEnv {
		plan.steps = append(plan.steps, StepPrepareConfigDrive)
	}
	plan.steps = append(plan.steps, StepRegisterMachine)
	if plan.snapshot.HasDisk || plan.snapshot.HasGuestEnv {
		for _, failureStep := range plan.steps {
			plan.compensations = append(plan.compensations, Compensation{
				FailureStep: failureStep, Steps: []Step{StepRemoveMachineStorage},
			})
		}
	}
	return plan, nil
}

func (s cloneService) Apply(ctx context.Context, plan ClonePlan) (domain.Machine, error) {
	if err := s.validatePlan(plan); err != nil {
		return domain.Machine{}, err
	}
	source, err := s.store.Resolve(ctx, plan.snapshot.SourceID)
	if err != nil {
		return domain.Machine{}, err
	}
	digest, err := cloneDefinitionDigest(source)
	if err != nil {
		return domain.Machine{}, err
	}
	if digest != plan.snapshot.Definition {
		return domain.Machine{}, staleClonePlan(plan, "source definition or lifecycle state changed")
	}
	if err := s.store.ValidateMachineClone(source); err != nil {
		return domain.Machine{}, err
	}
	if err := s.store.ValidateMachineRegistration(ctx, plan.target); err != nil {
		return domain.Machine{}, err
	}

	target := plan.target
	if plan.hasStep(StepCopyMachineDisk) {
		target.DiskPath, err = s.disk.Copy(ctx, source.DiskPath, plan.storagePath)
		if err != nil {
			return domain.Machine{}, s.withStorageCleanup(plan, "copy machine disk", err)
		}
	}
	if plan.hasStep(StepPrepareConfigDrive) {
		target.ConfigDrivePath, err = s.createConfigDrive(plan.storagePath, target.ID, source.Env)
		if err != nil {
			return domain.Machine{}, s.withStorageCleanup(plan, "prepare config drive", err)
		}
	}
	clone, err := s.store.CloneIf(ctx, source.ID, target, func(current domain.Machine) error {
		currentDigest, digestErr := cloneDefinitionDigest(current)
		if digestErr != nil {
			return digestErr
		}
		if currentDigest != plan.snapshot.Definition {
			return staleClonePlan(plan, "source definition or lifecycle state changed during storage preparation")
		}
		return nil
	})
	if err != nil {
		if !plan.snapshot.HasDisk && !plan.snapshot.HasGuestEnv {
			return domain.Machine{}, err
		}
		return domain.Machine{}, s.withStorageCleanup(plan, "register machine", err)
	}
	return clone, nil
}

func (s cloneService) validatePlan(plan ClonePlan) error {
	if s.store == nil {
		return invalidClonePlan("machine store is unavailable")
	}
	if !plan.valid || plan.operation != OperationClone || plan.snapshot.SourceID == "" ||
		plan.snapshot.SourceName == "" || plan.snapshot.State != domain.MachineStopped ||
		plan.target.ID == "" || plan.target.Name == "" || plan.target.State != domain.MachineStopped ||
		plan.target.Runtime != nil || plan.target.VsockCID == 0 || plan.target.CreatedAt.IsZero() {
		return invalidClonePlan("machine clone plan is uninitialized")
	}
	expectedPath, err := destructionStoragePath(s.store.Dir(), plan.target.ID)
	if err != nil {
		return err
	}
	if plan.storagePath != expectedPath {
		return invalidClonePlan("machine storage target changed")
	}
	wantSteps := make([]Step, 0, 3)
	if plan.snapshot.HasDisk {
		wantSteps = append(wantSteps, StepCopyMachineDisk)
		if s.disk == nil {
			return invalidClonePlan("disk copier is unavailable")
		}
	}
	if plan.snapshot.HasGuestEnv {
		wantSteps = append(wantSteps, StepPrepareConfigDrive)
		if s.createConfigDrive == nil {
			return invalidClonePlan("config drive preparer is unavailable")
		}
	}
	wantSteps = append(wantSteps, StepRegisterMachine)
	if !reflect.DeepEqual(plan.steps, wantSteps) {
		return invalidClonePlan("machine clone effects are invalid")
	}
	if (plan.snapshot.HasDisk || plan.snapshot.HasGuestEnv) && s.removeStorage == nil {
		return invalidClonePlan("machine storage cleanup is unavailable")
	}
	return nil
}

func (s cloneService) withStorageCleanup(plan ClonePlan, stage string, primary error) error {
	if err := s.removeStorage(plan.storagePath); err != nil {
		return &diagnostic.Error{
			Code: diagnostic.CodeInternal, Summary: "machine clone failed and cleanup was incomplete",
			Fields: []diagnostic.Field{
				{Label: "machine", Value: plan.target.Name}, {Label: "failed stage", Value: stage},
				{Label: "expected path", Value: plan.storagePath},
			},
			Hint: "inspect the machine storage directory before retrying", Cause: primary, Related: []error{err},
		}
	}
	return primary
}

func cloneDefinitionDigest(machine domain.Machine) ([sha256.Size]byte, error) {
	encoded, err := json.Marshal(machine)
	if err != nil {
		return [sha256.Size]byte{}, err
	}
	return sha256.Sum256(encoded), nil
}

func invalidClonePlan(problem string) error {
	return &diagnostic.Error{
		Code: diagnostic.CodeInternal, Summary: "machine clone plan is invalid",
		Fields: []diagnostic.Field{{Label: "problem", Value: problem}},
		Hint:   "create a new machine clone plan before applying it", Cause: ErrInvalidClonePlan,
	}
}

func staleClonePlan(plan ClonePlan, change string) error {
	return &diagnostic.Error{
		Code: diagnostic.CodeConflict, Summary: "machine changed after clone planning",
		Fields: []diagnostic.Field{{Label: "machine", Value: plan.snapshot.SourceName}, {Label: "change", Value: change}},
		Hint:   "inspect the source machine and retry cloning it", Cause: ErrInvalidClonePlan,
	}
}
