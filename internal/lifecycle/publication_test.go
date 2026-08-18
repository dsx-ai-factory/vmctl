package lifecycle

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/mutation"
	"github.com/awrenn/vm/internal/state"
)

func testPublication(host, guest int) domain.PortPublication {
	return domain.PortPublication{ListenAddress: "127.0.0.1", HostPort: host, GuestPort: guest, Protocol: "tcp"}
}

func runningPublicationMachine(publications ...domain.PortPublication) domain.Machine {
	return domain.Machine{
		ID: "machine-id", Name: "node", State: domain.MachineRunning, AllowEgress: true,
		Runtime: &domain.Runtime{QMPPath: "/qmp"}, Publications: publications,
	}
}

type failingPublicationStore struct {
	PublicationStore
	err error
}

func (s failingPublicationStore) Update(context.Context, string, func(*domain.Machine) error) (domain.Machine, error) {
	return domain.Machine{}, s.err
}

func TestMachineServicePublishesAndUnpublishesWithTypedPlans(t *testing.T) {
	store := state.New(t.TempDir())
	if err := store.Add(t.Context(), runningPublicationMachine()); err != nil {
		t.Fatal(err)
	}
	runtime := &fakeBackend{}
	service := NewMachineService(store, nil, runtime, nil)
	publication := testPublication(8080, 80)

	publish, err := service.PlanPublish(t.Context(), "node", publication)
	if err != nil {
		t.Fatal(err)
	}
	if publish.Resource() != (mutation.ResourceRef{Kind: mutation.ResourceMachine, ID: "machine-id"}) {
		t.Fatalf("publish resource = %#v", publish.Resource())
	}
	if publish.Operation() != OperationPublish || !reflect.DeepEqual(publish.Steps(), []Step{StepPublishPortRuntime, StepSavePortPublication}) {
		t.Fatalf("publish plan = operation %q, steps %#v", publish.Operation(), publish.Steps())
	}
	if !reflect.DeepEqual(publish.Compensations(), []Compensation{{FailureStep: StepSavePortPublication, Steps: []Step{StepUnpublishPortRuntime}}}) {
		t.Fatalf("publish compensation = %#v", publish.Compensations())
	}
	result, err := service.ApplyPublication(t.Context(), publish)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Machine.Publications) != 1 || result.Publication != publication {
		t.Fatalf("publish result = %#v", result)
	}

	listed, err := service.ListPublications(t.Context(), "node")
	if err != nil || len(listed) != 1 || listed[0].Publication != publication {
		t.Fatalf("listed publications = %#v, %v", listed, err)
	}
	unpublish, err := service.PlanUnpublish(t.Context(), publication.HostPort)
	if err != nil {
		t.Fatal(err)
	}
	if unpublish.Operation() != OperationUnpublish || !reflect.DeepEqual(unpublish.Steps(), []Step{StepUnpublishPortRuntime, StepRemovePortPublication}) {
		t.Fatalf("unpublish plan = operation %q, steps %#v", unpublish.Operation(), unpublish.Steps())
	}
	result, err = service.ApplyPublication(t.Context(), unpublish)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Machine.Publications) != 0 {
		t.Fatalf("machine retained publications: %#v", result.Machine.Publications)
	}
	if got, want := join(runtime.commands), "publish,unpublish"; got != want {
		t.Fatalf("runtime calls = %q, want %q", got, want)
	}
}

func TestMachineServicePublicationPlanDoesNotCaptureGuestEnvironment(t *testing.T) {
	store := state.New(t.TempDir())
	machine := runningPublicationMachine()
	machine.Env = map[string]string{"TOKEN": "publication-plan-secret"}
	if err := store.Add(t.Context(), machine); err != nil {
		t.Fatal(err)
	}
	service := NewMachineService(store, nil, &fakeBackend{}, nil)

	plan, err := service.PlanPublish(t.Context(), "node", testPublication(8080, 80))
	if err != nil {
		t.Fatal(err)
	}
	if rendered := fmt.Sprintf("%#v", plan); strings.Contains(rendered, "publication-plan-secret") {
		t.Fatalf("publication plan captured guest environment: %s", rendered)
	}
}

func TestMachineServicePublicationSaveFailureRollsBackRuntime(t *testing.T) {
	store := state.New(t.TempDir())
	if err := store.Add(t.Context(), runningPublicationMachine()); err != nil {
		t.Fatal(err)
	}
	stateErr := errors.New("state unavailable")
	runtime := &fakeBackend{}
	service := MachineService{publications: publicationService{
		Store: failingPublicationStore{PublicationStore: store, err: stateErr}, Runtime: runtime,
	}}

	_, err := service.Publish(t.Context(), "node", testPublication(8080, 80))
	want := "port publication could not be saved\n" +
		"  machine: node\n" +
		"  host endpoint: 127.0.0.1:8080\n" +
		"  recovery: the runtime change was rolled back\n" +
		"  hint: retry the operation"
	if err == nil || err.Error() != want {
		t.Fatalf("Publish error = %q, want %q", err, want)
	}
	if !errors.Is(err, stateErr) {
		t.Fatal("publish error does not retain state failure")
	}
	if got, want := join(runtime.commands), "publish,unpublish"; got != want {
		t.Fatalf("runtime calls = %q, want %q", got, want)
	}
}

func TestMachineServicePublicationRollbackFailureReportsDisagreement(t *testing.T) {
	store := state.New(t.TempDir())
	if err := store.Add(t.Context(), runningPublicationMachine()); err != nil {
		t.Fatal(err)
	}
	stateErr := errors.New("state unavailable")
	rollbackErr := errors.New("QMP unavailable")
	runtime := &fakeBackend{unpublishErr: rollbackErr}
	service := MachineService{publications: publicationService{
		Store: failingPublicationStore{PublicationStore: store, err: stateErr}, Runtime: runtime,
	}}

	_, err := service.Publish(t.Context(), "node", testPublication(8080, 80))
	want := "machine runtime and saved state may disagree\n" +
		"  machine: node\n" +
		"  operation: publish port\n" +
		"  host endpoint: 127.0.0.1:8080\n" +
		"  saved state: port is not published\n" +
		"  possible runtime state: port is published\n" +
		"  hint: inspect the machine before retrying"
	if err == nil || err.Error() != want {
		t.Fatalf("Publish error = %q, want %q", err, want)
	}
	if !errors.Is(err, stateErr) || !errors.Is(err, rollbackErr) {
		t.Fatal("publication disagreement does not retain state and rollback failures")
	}
}

func TestMachineServiceUnpublishSaveFailureReportsDisagreement(t *testing.T) {
	publication := testPublication(8080, 80)
	store := state.New(t.TempDir())
	if err := store.Add(t.Context(), runningPublicationMachine(publication)); err != nil {
		t.Fatal(err)
	}
	stateErr := errors.New("state unavailable")
	runtime := &fakeBackend{}
	service := MachineService{publications: publicationService{
		Store: failingPublicationStore{PublicationStore: store, err: stateErr}, Runtime: runtime,
	}}

	_, err := service.Unpublish(t.Context(), publication.HostPort)
	want := "machine runtime and saved state may disagree\n" +
		"  machine: node\n" +
		"  operation: remove port publication\n" +
		"  host endpoint: 127.0.0.1:8080\n" +
		"  saved state: port is published\n" +
		"  possible runtime state: port is not published\n" +
		"  hint: inspect the machine before retrying"
	if err == nil || err.Error() != want {
		t.Fatalf("Unpublish error = %q, want %q", err, want)
	}
	if !errors.Is(err, stateErr) {
		t.Fatal("unpublish disagreement does not retain state failure")
	}
	if got, want := join(runtime.commands), "unpublish"; got != want {
		t.Fatalf("runtime calls = %q, want %q", got, want)
	}
}

func TestMachineServiceRejectsStalePublicationPlanBeforeRuntime(t *testing.T) {
	store := state.New(t.TempDir())
	if err := store.Add(t.Context(), runningPublicationMachine()); err != nil {
		t.Fatal(err)
	}
	runtime := &fakeBackend{}
	service := NewMachineService(store, nil, runtime, nil)
	plan, err := service.PlanPublish(t.Context(), "node", testPublication(8080, 80))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Update(t.Context(), "machine-id", func(machine *domain.Machine) error {
		machine.Publications = append(machine.Publications, testPublication(9090, 90))
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	_, err = service.ApplyPublication(t.Context(), plan)
	want := "machine changed after port publication planning\n" +
		"  machine: node\n" +
		"  operation: publish\n" +
		"  change: saved machine state or publications changed\n" +
		"  hint: inspect the machine and retry the operation"
	if err == nil || err.Error() != want {
		t.Fatalf("ApplyPublication error = %q, want %q", err, want)
	}
	if !errors.Is(err, ErrInvalidPublicationPlan) {
		t.Fatal("stale publication plan does not retain ErrInvalidPublicationPlan")
	}
	if len(runtime.commands) != 0 {
		t.Fatalf("stale plan mutated runtime: %#v", runtime.commands)
	}
}

func TestMachineServiceClearsStoppedPublicationsWithoutRuntime(t *testing.T) {
	store := state.New(t.TempDir())
	machine := runningPublicationMachine(testPublication(8080, 80), testPublication(9090, 90))
	machine.State = domain.MachineStopped
	machine.Runtime = nil
	if err := store.Add(t.Context(), machine); err != nil {
		t.Fatal(err)
	}
	runtime := &fakeBackend{}
	service := NewMachineService(store, nil, runtime, nil)

	cleared, err := service.ClearPublications(t.Context(), "node")
	if err != nil {
		t.Fatal(err)
	}
	if len(cleared.Publications) != 0 {
		t.Fatalf("cleared machine publications = %#v", cleared.Publications)
	}
	if len(runtime.commands) != 0 {
		t.Fatalf("stopped clear mutated runtime: %#v", runtime.commands)
	}
}

func TestMachineServicePublicationValidationKeepsDiagnosticContract(t *testing.T) {
	store := state.New(t.TempDir())
	machine := runningPublicationMachine()
	machine.State = domain.MachineStopped
	machine.Runtime = nil
	if err := store.Add(t.Context(), machine); err != nil {
		t.Fatal(err)
	}
	service := NewMachineService(store, nil, &fakeBackend{}, nil)

	_, err := service.PlanPublish(t.Context(), "node", testPublication(8080, 80))
	want := "port cannot be published for a stopped machine\n" +
		"  machine: node\n" +
		"  current state: stopped\n" +
		"  required state: running\n" +
		"  hint: start the machine with 'vm start node' and retry"
	if err == nil || err.Error() != want {
		t.Fatalf("PlanPublish error = %q, want %q", err, want)
	}
}

func TestMachineServiceRejectsUninitializedPublicationPlan(t *testing.T) {
	store := state.New(t.TempDir())
	service := MachineService{publications: publicationService{Store: store, Runtime: &fakeBackend{}}}

	_, err := service.ApplyPublication(t.Context(), PublicationPlan{})
	want := "port publication plan is invalid\n" +
		"  problem: port publication plan is uninitialized\n" +
		"  hint: create a new port publication plan before applying it"
	if err == nil || err.Error() != want {
		t.Fatalf("ApplyPublication error = %q, want %q", err, want)
	}
	if !errors.Is(err, ErrInvalidPublicationPlan) {
		t.Fatal("invalid publication plan does not retain ErrInvalidPublicationPlan")
	}
}
