package network

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/awrenn/vm/internal/diagnostic"
	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/mutation"
	"github.com/awrenn/vm/internal/state"
)

type recordingExportRuntime struct {
	publishes  int
	hides      int
	observes   int
	publishErr error
	hideErr    error
	observeErr error
	observed   domain.ExportRuntimeState
	cancel     context.CancelFunc
}

func (r *recordingExportRuntime) Publish(context.Context, domain.Network, domain.NetworkExport) error {
	r.publishes++
	if r.cancel != nil {
		r.cancel()
	}
	return r.publishErr
}

func (r *recordingExportRuntime) Hide(context.Context, domain.Network, domain.NetworkExport) error {
	r.hides++
	return r.hideErr
}

func (r *recordingExportRuntime) Observe(context.Context, domain.Network, domain.NetworkExport) (domain.ExportRuntimeState, error) {
	r.observes++
	return r.observed, r.observeErr
}

type failingExportStore struct {
	*state.Store
	removeErr error
}

func (s *failingExportStore) RemoveNetworkExport(ctx context.Context, id string) error {
	if s.removeErr != nil {
		return s.removeErr
	}
	return s.Store.RemoveNetworkExport(ctx, id)
}

func exportTestNetwork(t *testing.T, store *state.Store) domain.Network {
	t.Helper()
	network := domain.Network{ID: "network-id", Name: "provisioning", Bridge: "vmbnetwork", MTU: 1500}
	if err := store.AddNetwork(t.Context(), network); err != nil {
		t.Fatal(err)
	}
	return network
}

func TestExportPlanIsReadOnlyAndExposesCommonLifecycleView(t *testing.T) {
	store := state.New(t.TempDir())
	network := exportTestNetwork(t, store)
	runtime := &recordingExportRuntime{}
	service := NewExportService(store, runtime)
	service.NewID = func() (string, error) { return "export-id", nil }
	service.Now = func() time.Time { return time.Date(2026, 8, 17, 12, 0, 0, 0, time.UTC) }

	plan, err := service.PlanExport(t.Context(), network)
	if err != nil {
		t.Fatal(err)
	}
	var shared mutation.Plan = plan
	if got := shared.Resource(); got != (mutation.ResourceRef{Kind: mutation.ResourceNetwork, ID: network.ID}) {
		t.Fatalf("resource = %#v", got)
	}
	if plan.Operation() != OperationExport || !plan.CreatesIdentity() || plan.Export().ID != "export-id" {
		t.Fatalf("plan = %#v", plan)
	}
	wantSteps := []mutation.Step{StepRecordExportApplying, StepPublishExport, StepRecordExportReady, StepObserveExport}
	if !reflect.DeepEqual(plan.Steps(), wantSteps) || plan.Reconciliation() != ReconciliationObserveExport {
		t.Fatalf("steps = %#v, reconciliation = %q", plan.Steps(), plan.Reconciliation())
	}
	steps := plan.Steps()
	steps[0] = StepHideExport
	compensations := plan.Compensations()
	compensations[0].Steps[0] = StepHideExport
	if !reflect.DeepEqual(plan.Steps(), wantSteps) || plan.Compensations()[0].Steps[0] != StepRecordExportReady {
		t.Fatal("export plan accessors exposed mutable internal slices")
	}
	if exports, err := store.ListNetworkExports(t.Context()); err != nil || len(exports) != 0 {
		t.Fatalf("exports after planning = %#v, %v", exports, err)
	}
	if runtime.publishes != 0 || runtime.observes != 0 {
		t.Fatalf("runtime calls after planning = publish %d observe %d", runtime.publishes, runtime.observes)
	}
}

func TestApplyExportRollsBackAfterRequestCancellation(t *testing.T) {
	store := state.New(t.TempDir())
	network := exportTestNetwork(t, store)
	runtimeErr := errors.New("publish failed")
	ctx, cancel := context.WithCancel(t.Context())
	service := NewExportService(store, &recordingExportRuntime{publishErr: runtimeErr, cancel: cancel})
	service.NewID = func() (string, error) { return "export-id", nil }
	plan, err := service.PlanExport(ctx, network)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := service.Apply(ctx, plan); !errors.Is(err, runtimeErr) {
		t.Fatalf("Apply() error = %v, want runtime failure", err)
	}
	exports, err := store.ListNetworkExports(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(exports) != 0 {
		t.Fatalf("exports after canceled apply = %#v, want rollback", exports)
	}
}

func TestApplyExportRejectsUninitializedPlanBeforeRuntimeMutation(t *testing.T) {
	store := state.New(t.TempDir())
	runtime := &recordingExportRuntime{}
	service := NewExportService(store, runtime)
	if _, err := service.Apply(t.Context(), ExportPlan{}); !errors.Is(err, ErrInvalidExportPlan) {
		t.Fatalf("Apply error = %v, want ErrInvalidExportPlan", err)
	} else if !diagnostic.IsCode(err, diagnostic.CodeInternal) {
		t.Fatalf("Apply error code = %v, want internal", err)
	}
	if runtime.publishes != 0 || runtime.hides != 0 || runtime.observes != 0 {
		t.Fatalf("runtime calls after invalid plan = %#v", runtime)
	}
}

func TestApplyExportRejectsStalePlanBeforeRuntimeMutation(t *testing.T) {
	store := state.New(t.TempDir())
	network := exportTestNetwork(t, store)
	runtime := &recordingExportRuntime{}
	service := NewExportService(store, runtime)
	service.NewID = func() (string, error) { return "planned-export", nil }
	plan, err := service.PlanExport(t.Context(), network)
	if err != nil {
		t.Fatal(err)
	}
	other := NewExport(network, "other-export", time.Now())
	if err := store.AddNetworkExport(t.Context(), other); err != nil {
		t.Fatal(err)
	}

	_, err = service.Apply(t.Context(), plan)
	if !errors.Is(err, ErrInvalidExportPlan) {
		t.Fatalf("Apply error = %v, want ErrInvalidExportPlan", err)
	} else if !diagnostic.IsCode(err, diagnostic.CodeConflict) {
		t.Fatalf("Apply error code = %v, want conflict", err)
	}
	want := "network export changed after planning\n" +
		"  network: provisioning\n" +
		"  change: network export identity changed\n" +
		"  hint: inspect the network and retry the operation"
	if err.Error() != want {
		t.Fatalf("Apply error = %q, want %q", err, want)
	}
	if runtime.publishes != 0 {
		t.Fatalf("publish calls = %d, want 0", runtime.publishes)
	}
}

func TestApplyExportRetainsRuntimeAndCompensationFailures(t *testing.T) {
	base := state.New(t.TempDir())
	network := exportTestNetwork(t, base)
	applyErr := errors.New("publish failed")
	rollbackErr := errors.New("remove intent failed")
	store := &failingExportStore{Store: base, removeErr: rollbackErr}
	runtime := &recordingExportRuntime{publishErr: applyErr}
	service := NewExportService(store, runtime)
	service.NewID = func() (string, error) { return "export-id", nil }
	plan, err := service.PlanExport(t.Context(), network)
	if err != nil {
		t.Fatal(err)
	}

	_, err = service.Apply(t.Context(), plan)
	if !errors.Is(err, applyErr) || !errors.Is(err, rollbackErr) {
		t.Fatalf("Apply error = %v, want primary and rollback causes", err)
	}
	if !strings.Contains(err.Error(), "saved state could not be restored") {
		t.Fatalf("Apply error = %q", err)
	}
	saved, lookupErr := base.NetworkExport(t.Context(), network.ID)
	if lookupErr != nil || saved.OperationState != domain.ExportApplying {
		t.Fatalf("saved export = %#v, %v", saved, lookupErr)
	}
}

func TestApplyExportClassifiesPostCommitObservationFailure(t *testing.T) {
	store := state.New(t.TempDir())
	network := exportTestNetwork(t, store)
	observeErr := errors.New("inspection failed")
	runtime := &recordingExportRuntime{observeErr: observeErr}
	service := NewExportService(store, runtime)
	service.NewID = func() (string, error) { return "export-id", nil }
	plan, err := service.PlanExport(t.Context(), network)
	if err != nil {
		t.Fatal(err)
	}

	result, err := service.Apply(t.Context(), plan)
	if !errors.Is(err, observeErr) || result.Export.ID != "export-id" {
		t.Fatalf("result = %#v, error = %v", result, err)
	}
	saved, lookupErr := store.NetworkExport(t.Context(), network.ID)
	if lookupErr != nil || saved.DesiredState != domain.ExportVisible || saved.OperationState != domain.ExportReady {
		t.Fatalf("saved export = %#v, %v", saved, lookupErr)
	}
	if runtime.publishes != 1 || runtime.observes != 1 {
		t.Fatalf("runtime calls = publish %d observe %d", runtime.publishes, runtime.observes)
	}
}
