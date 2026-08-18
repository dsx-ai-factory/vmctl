package image

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/awrenn/vm/internal/diagnostic"
	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/identifier"
	"github.com/awrenn/vm/internal/identity"
	"github.com/awrenn/vm/internal/lifecycle"
	"github.com/awrenn/vm/internal/mutation"
)

var (
	ErrInvalidPlan = errors.New("invalid image mutation plan")
	ErrImageInUse  = errors.New("image is in use")
)

type Store interface {
	Dir() string
	CheckImageBuild(context.Context, string) error
	PublishImage(context.Context, domain.Image) (domain.Image, error)
	PublishImportedImage(context.Context, domain.Image, bool) (domain.Image, error)
	ListImages(context.Context) ([]domain.Image, error)
	ResolveImage(context.Context, string) (domain.Image, error)
	VerifyImage(domain.Image) error
	InspectImageRemoval(context.Context, string) ([]domain.Image, []identifier.Candidate, error)
	RemoveImageIf(context.Context, string, func([]domain.Image, []identifier.Candidate) error) ([]domain.Image, error)
	InspectImagePrune(context.Context) ([]domain.Image, error)
	PruneImagesIf(context.Context, func([]domain.Image) error) ([]domain.Image, error)
}

type Builder interface {
	Build(context.Context, string, map[string]string) (domain.Image, error)
}

type MachineDestroyer interface {
	Destroy(context.Context, lifecycle.DestructionRequest) (domain.Machine, error)
}

type ImageService struct {
	Store    Store
	Machines MachineDestroyer
	Builder  Builder

	MachineTimeout time.Duration
	ensureIdentity func(string) (identity.Identity, error)
	newIdentifier  func() (string, error)
	now            func() time.Time
	remove         func(string) error
	removeAll      func(string) error
}

func NewImageService(store Store, machines MachineDestroyer, builder Builder) ImageService {
	return ImageService{
		Store: store, Machines: machines, Builder: builder, MachineTimeout: 30 * time.Second,
		ensureIdentity: identity.Ensure, newIdentifier: identifier.New,
		now: time.Now, remove: os.Remove, removeAll: os.RemoveAll,
	}
}

type Operation = mutation.Operation

const (
	OperationBuild  Operation = "build"
	OperationDelete Operation = "delete"
	OperationPrune  Operation = "prune"
)

type Step = mutation.Step

const (
	StepEnsureSSHIdentity        Step = "ensure-ssh-identity"
	StepBuildImageArtifact       Step = "build-image-artifact"
	StepPublishImage             Step = "publish-image"
	StepDestroyDependentMachines Step = "destroy-dependent-machines"
	StepRemoveImageRecords       Step = "remove-image-records"
	StepRemoveImageArtifacts     Step = "remove-image-artifacts"
)

type ReconciliationPolicy = mutation.ReconciliationPolicy

const (
	ReconciliationNone           ReconciliationPolicy = "none"
	ReconciliationInspectRuntime ReconciliationPolicy = "inspect-machine-runtime"
)

type DeletionRequest struct {
	Target string
	Force  bool
}

type DeletionTarget struct {
	RequestedTarget string
	ResourceID      string
	Versions        int
	Dependents      int
}

type imageSnapshot struct {
	ID       string
	Tag      string
	Hash     string
	Version  int64
	Current  bool
	DiskPath string
	Managed  bool
}

type DeletionPlan struct {
	valid          bool
	operation      Operation
	target         string
	resourceID     string
	force          bool
	images         []domain.Image
	snapshot       []imageSnapshot
	dependents     []identifier.Candidate
	steps          []Step
	reconciliation ReconciliationPolicy
}

func (p DeletionPlan) Resource() mutation.ResourceRef {
	return mutation.ResourceRef{Kind: mutation.ResourceImage, ID: p.resourceID}
}

func (p DeletionPlan) Operation() Operation { return p.operation }

func (p DeletionPlan) Target() DeletionTarget {
	return DeletionTarget{
		RequestedTarget: p.target, ResourceID: p.resourceID,
		Versions: len(p.snapshot), Dependents: len(p.dependents),
	}
}

func (p DeletionPlan) Force() bool { return p.force }

func (p DeletionPlan) Images() []domain.Image {
	return append([]domain.Image(nil), p.images...)
}

func (p DeletionPlan) Dependents() []identifier.Candidate {
	return append([]identifier.Candidate(nil), p.dependents...)
}

func (p DeletionPlan) Steps() []Step { return append([]Step(nil), p.steps...) }

func (p DeletionPlan) Reconciliation() ReconciliationPolicy { return p.reconciliation }

func (s ImageService) PlanDeletion(ctx context.Context, request DeletionRequest) (DeletionPlan, error) {
	if s.Store == nil {
		return DeletionPlan{}, invalidPlan("image store is unavailable")
	}
	if request.Target == "" {
		return DeletionPlan{}, invalidPlan("image deletion target is empty")
	}
	images, dependents, err := s.Store.InspectImageRemoval(ctx, request.Target)
	if err != nil {
		return DeletionPlan{}, err
	}
	if len(dependents) != 0 && !request.Force {
		return DeletionPlan{}, imageInUseError(request.Target, dependents)
	}
	if len(dependents) != 0 && s.Machines == nil {
		return DeletionPlan{}, invalidPlan("dependent machine destruction is unavailable")
	}
	plan := DeletionPlan{
		valid: true, operation: OperationDelete, target: request.Target,
		resourceID: canonicalResourceID(request.Target, images), force: request.Force,
		images: append([]domain.Image(nil), images...), snapshot: snapshotImages(images),
		dependents:     append([]identifier.Candidate(nil), dependents...),
		steps:          []Step{StepRemoveImageRecords, StepRemoveImageArtifacts},
		reconciliation: ReconciliationNone,
	}
	if len(dependents) != 0 {
		plan.steps = append([]Step{StepDestroyDependentMachines}, plan.steps...)
		plan.reconciliation = ReconciliationInspectRuntime
	}
	return plan, nil
}

func (s ImageService) ApplyDeletion(ctx context.Context, plan DeletionPlan) ([]domain.Image, error) {
	if err := s.validateDeletionPlan(plan); err != nil {
		return nil, err
	}
	images, dependents, err := s.Store.InspectImageRemoval(ctx, plan.target)
	if err != nil {
		return nil, err
	}
	if !reflect.DeepEqual(snapshotImages(images), plan.snapshot) || !reflect.DeepEqual(dependents, plan.dependents) {
		return nil, stalePlan(plan.target, "image versions or dependent machines changed")
	}
	for _, dependent := range plan.dependents {
		operationContext := ctx
		cancel := func() {}
		if s.MachineTimeout > 0 {
			operationContext, cancel = context.WithTimeout(ctx, s.MachineTimeout)
		}
		_, destroyErr := s.Machines.Destroy(operationContext, lifecycle.DestructionRequest{
			Target: dependent.ID, Force: true, RemovePublications: true, AllowStackManaged: true,
		})
		cancel()
		if destroyErr != nil {
			return nil, destroyErr
		}
	}
	removed, err := s.Store.RemoveImageIf(ctx, plan.target, func(current []domain.Image, blockers []identifier.Candidate) error {
		if !reflect.DeepEqual(snapshotImages(current), plan.snapshot) {
			return stalePlan(plan.target, "image versions changed during dependent cleanup")
		}
		if len(blockers) != 0 {
			return stalePlan(plan.target, "dependent machines changed during deletion")
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if err := s.removeArtifacts(ctx, removed, false); err != nil {
		return nil, err
	}
	return removed, nil
}

func (s ImageService) Delete(ctx context.Context, request DeletionRequest) ([]domain.Image, error) {
	plan, err := s.PlanDeletion(ctx, request)
	if err != nil {
		return nil, err
	}
	return s.ApplyDeletion(ctx, plan)
}

type PrunePlan struct {
	valid          bool
	operation      Operation
	images         []domain.Image
	snapshot       []imageSnapshot
	steps          []Step
	reconciliation ReconciliationPolicy
}

func (p PrunePlan) Resource() mutation.ResourceRef {
	return mutation.ResourceRef{Kind: mutation.ResourceImage, ID: "unused-versions"}
}

func (p PrunePlan) Operation() Operation { return p.operation }
func (p PrunePlan) Images() []domain.Image {
	return append([]domain.Image(nil), p.images...)
}
func (p PrunePlan) Steps() []Step                        { return append([]Step(nil), p.steps...) }
func (p PrunePlan) Reconciliation() ReconciliationPolicy { return p.reconciliation }

func (s ImageService) PlanPrune(ctx context.Context) (PrunePlan, error) {
	if s.Store == nil {
		return PrunePlan{}, invalidPlan("image store is unavailable")
	}
	images, err := s.Store.InspectImagePrune(ctx)
	if err != nil {
		return PrunePlan{}, err
	}
	return PrunePlan{
		valid: true, operation: OperationPrune,
		images: append([]domain.Image(nil), images...), snapshot: snapshotImages(images),
		steps:          []Step{StepRemoveImageRecords, StepRemoveImageArtifacts},
		reconciliation: ReconciliationNone,
	}, nil
}

func (s ImageService) ApplyPrune(ctx context.Context, plan PrunePlan) ([]domain.Image, error) {
	if err := s.validatePrunePlan(plan); err != nil {
		return nil, err
	}
	removed, err := s.Store.PruneImagesIf(ctx, func(current []domain.Image) error {
		if !reflect.DeepEqual(snapshotImages(current), plan.snapshot) {
			return stalePlan("unused versions", "prunable image versions changed")
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if err := s.removeArtifacts(ctx, removed, true); err != nil {
		return nil, err
	}
	return removed, nil
}

func (s ImageService) Prune(ctx context.Context) ([]domain.Image, error) {
	plan, err := s.PlanPrune(ctx)
	if err != nil {
		return nil, err
	}
	return s.ApplyPrune(ctx, plan)
}

func (s ImageService) validateDeletionPlan(plan DeletionPlan) error {
	if s.Store == nil {
		return invalidPlan("image store is unavailable")
	}
	if !plan.valid || plan.operation != OperationDelete || plan.target == "" ||
		plan.resourceID == "" || len(plan.snapshot) == 0 || len(plan.images) != len(plan.snapshot) {
		return invalidPlan("image deletion plan is uninitialized")
	}
	wantSteps := []Step{StepRemoveImageRecords, StepRemoveImageArtifacts}
	if len(plan.dependents) != 0 {
		if !plan.force {
			return invalidPlan("dependent machine destruction was not authorized")
		}
		if s.Machines == nil {
			return invalidPlan("dependent machine destruction is unavailable")
		}
		wantSteps = append([]Step{StepDestroyDependentMachines}, wantSteps...)
	}
	if !reflect.DeepEqual(plan.steps, wantSteps) {
		return invalidPlan("image deletion effects are invalid")
	}
	if s.remove == nil || s.removeAll == nil {
		return invalidPlan("image artifact cleanup is unavailable")
	}
	return nil
}

func (s ImageService) validatePrunePlan(plan PrunePlan) error {
	if s.Store == nil {
		return invalidPlan("image store is unavailable")
	}
	if !plan.valid || plan.operation != OperationPrune || len(plan.images) != len(plan.snapshot) {
		return invalidPlan("image prune plan is uninitialized")
	}
	if !reflect.DeepEqual(plan.steps, []Step{StepRemoveImageRecords, StepRemoveImageArtifacts}) {
		return invalidPlan("image prune effects are invalid")
	}
	if s.remove == nil || s.removeAll == nil {
		return invalidPlan("image artifact cleanup is unavailable")
	}
	return nil
}

func (s ImageService) removeArtifacts(ctx context.Context, images []domain.Image, pruned bool) error {
	remaining, err := s.Store.ListImages(ctx)
	if err != nil {
		return err
	}
	retainedPaths := make(map[string]struct{}, len(remaining))
	for _, image := range remaining {
		if image.DiskPath != "" {
			retainedPaths[image.DiskPath] = struct{}{}
		}
	}
	removedPaths := make(map[string]struct{}, len(images))
	for _, image := range images {
		path := image.DiskPath
		if path == "" {
			continue
		}
		if _, retained := retainedPaths[path]; retained {
			continue
		}
		if _, removed := removedPaths[path]; removed {
			continue
		}
		if image.Managed {
			expected := filepath.Join(s.Store.Dir(), "images", strings.TrimPrefix(image.Hash, "sha256:"))
			if filepath.Clean(filepath.Dir(path)) != filepath.Clean(expected) || !strings.HasPrefix(filepath.Base(path), "disk.") {
				return &diagnostic.Error{
					Code: diagnostic.CodeCorrupt, Summary: "managed image artifact failed deletion safety validation",
					Fields: []diagnostic.Field{{Label: "image", Value: image.Tag}, {Label: "hash", Value: image.Hash}, {Label: "recorded path", Value: path}, {Label: "expected directory", Value: expected}},
					Hint:   "inspect the state database and image storage; no artifact was removed",
				}
			}
			if err := s.removeAll(expected); err != nil {
				return deletedArtifactError(image, expected, pruned, err)
			}
		} else if err := s.remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return deletedArtifactError(image, path, pruned, err)
		}
		removedPaths[path] = struct{}{}
	}
	return nil
}

type ImageInUseError struct {
	Target   string
	Machines []identifier.Candidate
}

func (e *ImageInUseError) Error() string {
	return fmt.Sprintf("%s: %q is referenced by %d machine(s)", ErrImageInUse, e.Target, len(e.Machines))
}

func (e *ImageInUseError) Unwrap() error { return ErrImageInUse }

func imageInUseError(target string, blockers []identifier.Candidate) error {
	lines := make([]string, 0, len(blockers))
	for _, blocker := range blockers {
		lines = append(lines, fmt.Sprintf("%s  %s", shortReference(blocker.ID), blocker.Name))
	}
	return &diagnostic.Error{
		Code: diagnostic.CodeConflict, Summary: "image cannot be deleted while machines use it",
		Fields: []diagnostic.Field{{Label: "requested image", Value: target}, {Label: "dependent machines", Lines: lines}},
		Hint:   fmt.Sprintf("destroy the machines first, or use 'vm image delete --force %s'", target),
		Cause:  &ImageInUseError{Target: target, Machines: append([]identifier.Candidate(nil), blockers...)},
	}
}

func invalidPlan(problem string) error {
	return &diagnostic.Error{
		Code: diagnostic.CodeInternal, Summary: "image mutation plan is invalid",
		Fields: []diagnostic.Field{{Label: "problem", Value: problem}},
		Hint:   "create a new image mutation plan before applying it", Cause: ErrInvalidPlan,
	}
}

func stalePlan(target, change string) error {
	return &diagnostic.Error{
		Code: diagnostic.CodeConflict, Summary: "image catalog changed after mutation planning",
		Fields: []diagnostic.Field{{Label: "image", Value: target}, {Label: "change", Value: change}},
		Hint:   "inspect the image catalog and retry the operation", Cause: ErrInvalidPlan,
	}
}

func deletedArtifactError(image domain.Image, path string, pruned bool, cause error) error {
	summary := "image was deleted but its artifact could not be removed"
	if pruned {
		summary = "image version was pruned but its artifact could not be removed"
	}
	return &diagnostic.Error{
		Code: diagnostic.CodeUnavailable, Summary: summary,
		Fields: []diagnostic.Field{
			{Label: "image", Value: image.Tag}, {Label: "version", Value: strconv.FormatInt(image.Version, 10)},
			{Label: "hash", Value: image.Hash}, {Label: "orphaned path", Value: path},
		},
		Hint: "inspect and remove the orphaned directory manually", Cause: cause,
	}
}

func snapshotImages(images []domain.Image) []imageSnapshot {
	result := make([]imageSnapshot, len(images))
	for index, image := range images {
		result[index] = imageSnapshot{
			ID: image.ID, Tag: image.Tag, Hash: image.Hash, Version: image.Version,
			Current: image.Current, DiskPath: image.DiskPath, Managed: image.Managed,
		}
	}
	return result
}

func canonicalResourceID(target string, images []domain.Image) string {
	for _, image := range images {
		if image.Tag == target {
			return "name:" + target
		}
	}
	hashes := make([]string, 0, len(images))
	for _, image := range images {
		hashes = append(hashes, image.Hash)
	}
	sort.Strings(hashes)
	if len(hashes) != 0 {
		return "hash:" + hashes[0]
	}
	return ""
}

func shortReference(id string) string {
	if len(id) <= 8 {
		return id
	}
	return id[:8]
}
