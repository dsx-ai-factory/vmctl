package image

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/identifier"
	"github.com/awrenn/vm/internal/identity"
	"github.com/awrenn/vm/internal/lifecycle"
	"github.com/awrenn/vm/internal/state"
)

const (
	testImageID   = "aa000000-0000-4000-8000-000000000000"
	testMachineID = "bb000000-0000-4000-8000-000000000000"
)

func TestImageServicePlansAndAppliesBuild(t *testing.T) {
	store := state.New(t.TempDir())
	source := filepath.Join(t.TempDir(), "built.qcow2")
	if err := os.WriteFile(source, []byte("built image"), 0o600); err != nil {
		t.Fatal(err)
	}
	var gotDirectory string
	var gotVariables map[string]string
	builder := imageBuilderFunc(func(_ context.Context, directory string, variables map[string]string) (domain.Image, error) {
		gotDirectory = directory
		gotVariables = variables
		return domain.Image{DiskPath: source, Format: "qcow2", Arch: "x86_64"}, nil
	})
	service := NewImageService(store, nil, builder)
	service.ensureIdentity = func(string) (identity.Identity, error) {
		return identity.Identity{PublicKey: "ssh-ed25519 public vm-managed\n", PrivateKeyPath: "/keys/private"}, nil
	}
	service.newIdentifier = func() (string, error) { return testImageID, nil }
	createdAt := time.Date(2026, 8, 18, 10, 30, 0, 0, time.FixedZone("test", -7*60*60))
	service.now = func() time.Time { return createdAt }
	profile := &BuildProfile{
		DisplayName: "test/node", Suite: "test", Name: "node", Protocol: 1,
		DefinitionDigest: "sha256:definition", BuildDigest: "sha256:build",
	}

	plan, err := service.PlanBuild(t.Context(), BuildRequest{
		Tag: "profiles/test-node", Directory: "/build/context", ExpectedArch: "x86_64", Profile: profile,
	})

	if err != nil {
		t.Fatal(err)
	}
	if got, want := plan.Operation(), OperationBuild; got != want {
		t.Fatalf("operation = %q, want %q", got, want)
	}
	if got, want := plan.Resource().ID, "name:profiles/test-node"; got != want {
		t.Fatalf("resource ID = %q, want %q", got, want)
	}
	if got, want := plan.Steps(), []Step{StepEnsureSSHIdentity, StepBuildImageArtifact, StepPublishImage}; !reflect.DeepEqual(got, want) {
		t.Fatalf("steps = %#v, want %#v", got, want)
	}
	target := plan.Target()
	if target.ImageID != testImageID || target.Tag != "profiles/test-node" || target.Directory != "/build/context" ||
		target.ExpectedArch != "x86_64" || !target.CreatedAt.Equal(createdAt.UTC()) || !reflect.DeepEqual(target.Profile, profile) {
		t.Fatalf("target = %#v", target)
	}
	target.Profile.Name = "changed"
	if plan.Target().Profile.Name != "node" {
		t.Fatal("mutating returned profile changed build plan")
	}
	steps := plan.Steps()
	steps[0] = StepPublishImage
	if plan.Steps()[0] != StepEnsureSSHIdentity {
		t.Fatal("mutating returned steps changed build plan")
	}
	formattedPlan := fmt.Sprintf("%#v", plan)
	if strings.Contains(formattedPlan, "ssh-ed25519 public") || strings.Contains(formattedPlan, "/keys/private") {
		t.Fatalf("build plan contains SSH identity material: %s", formattedPlan)
	}

	published, err := service.ApplyBuild(t.Context(), plan)
	if err != nil {
		t.Fatal(err)
	}
	if gotDirectory != "/build/context" {
		t.Fatalf("builder directory = %q", gotDirectory)
	}
	if gotVariables["vm_ssh_authorized_key"] != "ssh-ed25519 public vm-managed" ||
		gotVariables["vm_ssh_private_key_file"] != "/keys/private" {
		t.Fatalf("builder variables = %#v", gotVariables)
	}
	if published.ID != testImageID || published.Tag != "profiles/test-node" || !published.CreatedAt.Equal(createdAt.UTC()) ||
		published.ProfileSuite != "test" || published.ProfileName != "node" || published.ProfileProtocol != 1 ||
		published.ProfileDefinitionDigest != "sha256:definition" || published.ProfileBuildDigest != "sha256:build" ||
		!published.Managed || published.Hash == "" {
		t.Fatalf("published image = %#v", published)
	}
}

func TestImageServiceRejectsProfileArchitectureMismatch(t *testing.T) {
	store := state.New(t.TempDir())
	service := NewImageService(store, nil, imageBuilderFunc(func(context.Context, string, map[string]string) (domain.Image, error) {
		return domain.Image{Arch: "aarch64"}, nil
	}))
	service.ensureIdentity = func(string) (identity.Identity, error) { return identity.Identity{}, nil }
	service.newIdentifier = func() (string, error) { return testImageID, nil }
	service.now = func() time.Time { return time.Date(2026, 8, 18, 0, 0, 0, 0, time.UTC) }

	_, err := service.Build(t.Context(), BuildRequest{
		Tag: "profiles/test-node", Directory: "/build/context", ExpectedArch: "x86_64",
		Profile: &BuildProfile{DisplayName: "test/node"},
	})
	const want = "profile image architecture does not match its defaults\n  profile: test/node\n  profile architecture: x86_64\n  image architecture: aarch64\n  hint: correct the embedded Packer manifest metadata"
	if err == nil || err.Error() != want {
		t.Fatalf("Build() error = %q, want %q", err, want)
	}
	if images, listErr := store.ListImages(t.Context()); listErr != nil || len(images) != 0 {
		t.Fatalf("images after rejected build = %#v, %v", images, listErr)
	}
}

func TestImageServiceRejectsLegacyDependencyIntroducedDuringBuild(t *testing.T) {
	store := state.New(t.TempDir())
	legacy := addLegacyImage(t, store, "cc000000-0000-4000-8000-000000000000", "legacy/base", filepath.Join(t.TempDir(), "legacy.qcow2"))
	source := filepath.Join(t.TempDir(), "built.qcow2")
	if err := os.WriteFile(source, []byte("built image"), 0o600); err != nil {
		t.Fatal(err)
	}
	builder := imageBuilderFunc(func(context.Context, string, map[string]string) (domain.Image, error) {
		if err := store.Add(t.Context(), domain.Machine{
			ID: testMachineID, Name: "late-node", Image: legacy.Tag,
			BackingImageID: legacy.ID, BackingImageHash: legacy.Hash,
			State: domain.MachineStopped, CreatedAt: time.Now().UTC(),
		}); err != nil {
			return domain.Image{}, err
		}
		return domain.Image{DiskPath: source, Format: "qcow2", Arch: "x86_64"}, nil
	})
	service := NewImageService(store, nil, builder)
	service.ensureIdentity = func(string) (identity.Identity, error) { return identity.Identity{}, nil }
	service.newIdentifier = func() (string, error) { return testImageID, nil }
	service.now = func() time.Time { return time.Date(2026, 8, 18, 0, 0, 0, 0, time.UTC) }

	_, err := service.Build(t.Context(), BuildRequest{Tag: "new/base", Directory: "/build/context"})
	want := fmt.Sprintf("image cannot be built while a machine uses a legacy image\n  requested image: new/base\n  dependent machine: late-node\n  legacy image: legacy/base\n  legacy version: %d\n  legacy artifact: %s\n  hint: destroy the machine before building the image", legacy.Version, legacy.DiskPath)
	if err == nil || err.Error() != want {
		t.Fatalf("Build() error = %q, want %q", err, want)
	}
	images, listErr := store.ListImages(t.Context())
	if listErr != nil {
		t.Fatal(listErr)
	}
	if len(images) != 1 || images[0].ID != legacy.ID {
		t.Fatalf("images after publication race = %#v", images)
	}
	entries, readErr := os.ReadDir(filepath.Join(store.Dir(), "images"))
	if readErr != nil {
		t.Fatal(readErr)
	}
	if len(entries) != 0 {
		t.Fatalf("publication race left managed artifacts: %#v", entries)
	}
}

func TestImageServicePlansAndAppliesDeletion(t *testing.T) {
	store := state.New(t.TempDir())
	image := addLegacyImage(t, store, testImageID, "base", filepath.Join(t.TempDir(), "base.qcow2"))
	service := NewImageService(store, nil, nil)

	plan, err := service.PlanDeletion(t.Context(), DeletionRequest{Target: image.Tag})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := plan.Operation(), OperationDelete; got != want {
		t.Fatalf("operation = %q, want %q", got, want)
	}
	if got, want := plan.Resource().ID, "name:base"; got != want {
		t.Fatalf("resource ID = %q, want %q", got, want)
	}
	if got, want := plan.Steps(), []Step{StepRemoveImageRecords, StepRemoveImageArtifacts}; !reflect.DeepEqual(got, want) {
		t.Fatalf("steps = %#v, want %#v", got, want)
	}
	steps := plan.Steps()
	steps[0] = StepDestroyDependentMachines
	if plan.Steps()[0] != StepRemoveImageRecords {
		t.Fatal("mutating returned steps changed deletion plan")
	}
	images := plan.Images()
	images[0].Tag = "changed"
	if plan.Images()[0].Tag != image.Tag {
		t.Fatal("mutating returned images changed deletion plan")
	}

	removed, err := service.ApplyDeletion(t.Context(), plan)
	if err != nil {
		t.Fatal(err)
	}
	if len(removed) != 1 || removed[0].ID != image.ID {
		t.Fatalf("removed images = %#v", removed)
	}
	if _, err := store.ResolveImage(t.Context(), image.Tag); !errors.Is(err, identifier.ErrNotFound) {
		t.Fatalf("ResolveImage() error = %v", err)
	}
	if _, err := os.Stat(image.DiskPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("artifact remains: %v", err)
	}
}

func TestImageServiceRejectsDeletionWithDependents(t *testing.T) {
	store := state.New(t.TempDir())
	image := addLegacyImage(t, store, testImageID, "base", filepath.Join(t.TempDir(), "base.qcow2"))
	if err := store.Add(t.Context(), domain.Machine{
		ID: testMachineID, Name: "node", Image: image.Tag,
		BackingImageID: image.ID, BackingImageHash: image.Hash,
		State: domain.MachineStopped, CreatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	service := NewImageService(store, nil, nil)

	_, err := service.PlanDeletion(t.Context(), DeletionRequest{Target: image.Tag})
	if !errors.Is(err, ErrImageInUse) {
		t.Fatalf("PlanDeletion() error = %v", err)
	}
	const want = "image cannot be deleted while machines use it\n  requested image: base\n  dependent machines:\n    bb000000  node\n  hint: destroy the machines first, or use 'vm image delete --force base'"
	if got := err.Error(); got != want {
		t.Fatalf("error = %q, want %q", got, want)
	}
}

func TestImageServiceForceDeletionUsesMachineService(t *testing.T) {
	store := state.New(t.TempDir())
	image := addLegacyImage(t, store, testImageID, "base", filepath.Join(t.TempDir(), "base.qcow2"))
	machineDirectory := filepath.Join(store.Dir(), "machines", testMachineID)
	if err := os.MkdirAll(machineDirectory, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(machineDirectory, "disk.qcow2"), []byte("overlay"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := store.Add(t.Context(), domain.Machine{
		ID: testMachineID, Name: "node", Image: image.Tag,
		BackingImageID: image.ID, BackingImageHash: image.Hash,
		DiskPath: filepath.Join(machineDirectory, "disk.qcow2"),
		State:    domain.MachineStopped, CreatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	destroyer := &recordingMachineDestroyer{MachineDestroyer: lifecycle.NewMachineService(store, nil, nil, nil)}
	service := NewImageService(store, destroyer, nil)

	plan, err := service.PlanDeletion(t.Context(), DeletionRequest{Target: image.Tag, Force: true})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := plan.Steps(), []Step{StepDestroyDependentMachines, StepRemoveImageRecords, StepRemoveImageArtifacts}; !reflect.DeepEqual(got, want) {
		t.Fatalf("steps = %#v, want %#v", got, want)
	}
	if !plan.Force() || plan.Reconciliation() != ReconciliationInspectRuntime {
		t.Fatalf("force/reconciliation = %t, %q", plan.Force(), plan.Reconciliation())
	}
	if _, err := service.ApplyDeletion(t.Context(), plan); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(destroyer.targets, []string{testMachineID}) {
		t.Fatalf("destroyed machines = %#v", destroyer.targets)
	}
	if _, err := store.Resolve(t.Context(), testMachineID); !errors.Is(err, identifier.ErrNotFound) {
		t.Fatalf("machine remains: %v", err)
	}
	if _, err := os.Stat(machineDirectory); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("machine storage remains: %v", err)
	}
}

func TestImageServiceRejectsStaleDeletionBeforeEffects(t *testing.T) {
	store := state.New(t.TempDir())
	first := addLegacyImage(t, store, testImageID, "base", filepath.Join(t.TempDir(), "first.qcow2"))
	service := NewImageService(store, nil, nil)
	plan, err := service.PlanDeletion(t.Context(), DeletionRequest{Target: first.Tag})
	if err != nil {
		t.Fatal(err)
	}
	addLegacyImage(t, store, "cc000000-0000-4000-8000-000000000000", first.Tag, filepath.Join(t.TempDir(), "second.qcow2"))

	_, err = service.ApplyDeletion(t.Context(), plan)
	if !errors.Is(err, ErrInvalidPlan) {
		t.Fatalf("ApplyDeletion() error = %v", err)
	}
	const want = "image catalog changed after mutation planning\n  image: base\n  change: image versions or dependent machines changed\n  hint: inspect the image catalog and retry the operation"
	if got := err.Error(); got != want {
		t.Fatalf("error = %q, want %q", got, want)
	}
	if _, statErr := os.Stat(first.DiskPath); statErr != nil {
		t.Fatalf("stale plan removed artifact: %v", statErr)
	}
}

func TestImageServiceRejectsDependencyRaceInsideDeletionTransaction(t *testing.T) {
	base := state.New(t.TempDir())
	image := addLegacyImage(t, base, testImageID, "base", filepath.Join(t.TempDir(), "base.qcow2"))
	store := &racingImageStore{Store: base, image: image}
	service := NewImageService(store, nil, nil)
	plan, err := service.PlanDeletion(t.Context(), DeletionRequest{Target: image.Tag})
	if err != nil {
		t.Fatal(err)
	}

	_, err = service.ApplyDeletion(t.Context(), plan)
	if !errors.Is(err, ErrInvalidPlan) || !strings.Contains(err.Error(), "dependent machines changed during deletion") {
		t.Fatalf("ApplyDeletion() error = %v", err)
	}
	if _, resolveErr := base.ResolveImage(t.Context(), image.Tag); resolveErr != nil {
		t.Fatalf("raced image was removed: %v", resolveErr)
	}
	if _, statErr := os.Stat(image.DiskPath); statErr != nil {
		t.Fatalf("raced image artifact was removed: %v", statErr)
	}
}

func TestImageServiceReportsDeletedArtifactCleanupFailure(t *testing.T) {
	store := state.New(t.TempDir())
	image := addLegacyImage(t, store, testImageID, "base", filepath.Join(t.TempDir(), "base.qcow2"))
	removeErr := errors.New("remove artifact")
	service := NewImageService(store, nil, nil)
	service.remove = func(string) error { return removeErr }
	plan, err := service.PlanDeletion(t.Context(), DeletionRequest{Target: image.Tag})
	if err != nil {
		t.Fatal(err)
	}

	_, err = service.ApplyDeletion(t.Context(), plan)
	if !errors.Is(err, removeErr) {
		t.Fatalf("ApplyDeletion() error = %v", err)
	}
	want := fmt.Sprintf("image was deleted but its artifact could not be removed\n  image: base\n  version: %d\n  hash: %s\n  orphaned path: %s\n  hint: inspect and remove the orphaned directory manually", image.Version, image.Hash, image.DiskPath)
	if got := err.Error(); got != want {
		t.Fatalf("error = %q, want %q", got, want)
	}
	if _, resolveErr := store.ResolveImage(t.Context(), image.Tag); !errors.Is(resolveErr, identifier.ErrNotFound) {
		t.Fatalf("deleted image record remains: %v", resolveErr)
	}
}

func TestImageServiceRejectsUnsafeManagedArtifactPath(t *testing.T) {
	store := state.New(t.TempDir())
	image := domain.Image{
		ID: testImageID, Tag: "base", Hash: "sha256:" + strings.Repeat("a", 64),
		DiskPath: filepath.Join(t.TempDir(), "disk.qcow2"), Managed: true, CreatedAt: time.Now().UTC(),
	}
	if err := os.WriteFile(image.DiskPath, []byte("disk"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := store.AddImage(t.Context(), image); err != nil {
		t.Fatal(err)
	}
	image, err := store.ResolveImage(t.Context(), image.Tag)
	if err != nil {
		t.Fatal(err)
	}
	service := NewImageService(store, nil, nil)

	_, err = service.Delete(t.Context(), DeletionRequest{Target: image.Tag})
	if err == nil {
		t.Fatal("Delete() unexpectedly succeeded")
	}
	expectedDirectory := filepath.Join(store.Dir(), "images", strings.TrimPrefix(image.Hash, "sha256:"))
	want := fmt.Sprintf("managed image artifact failed deletion safety validation\n  image: base\n  hash: %s\n  recorded path: %s\n  expected directory: %s\n  hint: inspect the state database and image storage; no artifact was removed", image.Hash, image.DiskPath, expectedDirectory)
	if got := err.Error(); got != want {
		t.Fatalf("error = %q, want %q", got, want)
	}
	if _, statErr := os.Stat(image.DiskPath); statErr != nil {
		t.Fatalf("unsafe artifact was removed: %v", statErr)
	}
}

func TestImageServicePlansAndAppliesPrune(t *testing.T) {
	store := state.New(t.TempDir())
	first := addLegacyImage(t, store, testImageID, "base", filepath.Join(t.TempDir(), "first.qcow2"))
	second := addLegacyImage(t, store, "cc000000-0000-4000-8000-000000000000", "base", filepath.Join(t.TempDir(), "second.qcow2"))
	service := NewImageService(store, nil, nil)

	plan, err := service.PlanPrune(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if plan.Operation() != OperationPrune || plan.Resource().ID != "unused-versions" {
		t.Fatalf("plan operation/resource = %q, %#v", plan.Operation(), plan.Resource())
	}
	if got := plan.Images(); len(got) != 1 || got[0].ID != first.ID {
		t.Fatalf("prunable images = %#v", got)
	}
	removed, err := service.ApplyPrune(t.Context(), plan)
	if err != nil {
		t.Fatal(err)
	}
	if len(removed) != 1 || removed[0].ID != first.ID {
		t.Fatalf("pruned images = %#v", removed)
	}
	if _, err := os.Stat(first.DiskPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("pruned artifact remains: %v", err)
	}
	if current, err := store.ResolveImage(t.Context(), second.Tag); err != nil || current.ID != second.ID {
		t.Fatalf("current image = %#v, %v", current, err)
	}
}

func TestImageServiceRejectsUninitializedPlans(t *testing.T) {
	service := NewImageService(state.New(t.TempDir()), nil, nil)
	_, err := service.ApplyDeletion(t.Context(), DeletionPlan{})
	if !errors.Is(err, ErrInvalidPlan) {
		t.Fatalf("ApplyDeletion() error = %v", err)
	}
	const wantDeletion = "image mutation plan is invalid\n  problem: image deletion plan is uninitialized\n  hint: create a new image mutation plan before applying it"
	if got := err.Error(); got != wantDeletion {
		t.Fatalf("deletion error = %q, want %q", got, wantDeletion)
	}
	_, err = service.ApplyPrune(t.Context(), PrunePlan{})
	if !errors.Is(err, ErrInvalidPlan) {
		t.Fatalf("ApplyPrune() error = %v", err)
	}
	const wantPrune = "image mutation plan is invalid\n  problem: image prune plan is uninitialized\n  hint: create a new image mutation plan before applying it"
	if got := err.Error(); got != wantPrune {
		t.Fatalf("prune error = %q, want %q", got, wantPrune)
	}
	service.Builder = imageBuilderFunc(func(context.Context, string, map[string]string) (domain.Image, error) {
		return domain.Image{}, nil
	})
	_, err = service.ApplyBuild(t.Context(), BuildPlan{})
	if !errors.Is(err, ErrInvalidPlan) {
		t.Fatalf("ApplyBuild() error = %v", err)
	}
	const wantBuild = "image mutation plan is invalid\n  problem: image build plan is uninitialized\n  hint: create a new image mutation plan before applying it"
	if got := err.Error(); got != wantBuild {
		t.Fatalf("build error = %q, want %q", got, wantBuild)
	}
}

type imageBuilderFunc func(context.Context, string, map[string]string) (domain.Image, error)

func (fn imageBuilderFunc) Build(ctx context.Context, directory string, variables map[string]string) (domain.Image, error) {
	return fn(ctx, directory, variables)
}

type recordingMachineDestroyer struct {
	MachineDestroyer
	targets []string
}

func (d *recordingMachineDestroyer) Destroy(ctx context.Context, request lifecycle.DestructionRequest) (domain.Machine, error) {
	d.targets = append(d.targets, request.Target)
	return d.MachineDestroyer.Destroy(ctx, request)
}

type racingImageStore struct {
	*state.Store
	image domain.Image
}

func (s *racingImageStore) RemoveImageIf(ctx context.Context, target string, check func([]domain.Image, []identifier.Candidate) error) ([]domain.Image, error) {
	if err := s.Add(ctx, domain.Machine{
		ID: testMachineID, Name: "late-node", Image: s.image.Tag,
		BackingImageID: s.image.ID, BackingImageHash: s.image.Hash,
		State: domain.MachineStopped, CreatedAt: time.Now().UTC(),
	}); err != nil {
		return nil, err
	}
	return s.Store.RemoveImageIf(ctx, target, check)
}

func addLegacyImage(t *testing.T, store *state.Store, id, tag, path string) domain.Image {
	t.Helper()
	if err := os.WriteFile(path, []byte(id), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := store.AddImage(t.Context(), domain.Image{
		ID: id, Tag: tag, DiskPath: path, Format: "qcow2", CreatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	image, err := store.ResolveImage(t.Context(), tag)
	if err != nil {
		t.Fatal(err)
	}
	return image
}
