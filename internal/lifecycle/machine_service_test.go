package lifecycle

import (
	"reflect"
	"testing"

	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/mutation"
	"github.com/awrenn/vm/internal/state"
)

func TestMachineServicePlansExposeSharedMutationView(t *testing.T) {
	store := state.New(t.TempDir())
	if err := store.Add(t.Context(), domain.Machine{ID: "machine-id", Name: "node", State: domain.MachineStopped}); err != nil {
		t.Fatal(err)
	}
	service := NewMachineService(store, nil, &fakeBackend{}, nil)

	start, err := service.PlanStart(t.Context(), "node")
	if err != nil {
		t.Fatal(err)
	}
	create, err := service.PlanCreation(t.Context(), CreationRequest{
		Machine: domain.Machine{ID: "new-machine-id", Name: "new-node", State: domain.MachineStopped},
	})

	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name      string
		plan      mutation.Plan
		operation mutation.Operation
		steps     []mutation.Step
		resource  mutation.ResourceRef
	}{
		{
			name: "transition", plan: start, operation: OperationStart,
			steps:    []mutation.Step{StepStartRuntime, StepSaveRunningState},
			resource: mutation.ResourceRef{Kind: mutation.ResourceMachine, ID: "machine-id"},
		},
		{
			name: "creation", plan: create, operation: OperationCreate,
			steps:    []mutation.Step{StepRegisterMachine},
			resource: mutation.ResourceRef{Kind: mutation.ResourceMachine, ID: "new-machine-id"},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if test.plan.Resource() != test.resource {
				t.Fatalf("resource = %#v, want %#v", test.plan.Resource(), test.resource)
			}
			if test.plan.Operation() != test.operation {
				t.Fatalf("operation = %q, want %q", test.plan.Operation(), test.operation)
			}
			if !reflect.DeepEqual(test.plan.Steps(), test.steps) {
				t.Fatalf("steps = %#v, want %#v", test.plan.Steps(), test.steps)
			}
		})
	}
}

func TestMachineServiceExposesMachineSpecificTransitions(t *testing.T) {
	store := state.New(t.TempDir())
	if err := store.Add(t.Context(), domain.Machine{ID: "machine-id", Name: "node", State: domain.MachineRunning}); err != nil {
		t.Fatal(err)
	}
	service := NewMachineService(store, nil, &fakeBackend{}, nil)

	freeze, err := service.PlanFreeze(t.Context(), "node")
	if err != nil {
		t.Fatal(err)
	}
	if freeze.Operation() != OperationFreeze || freeze.Target().ResultState != domain.MachineFrozen {
		t.Fatalf("freeze plan = operation %q, target %#v", freeze.Operation(), freeze.Target())
	}
}
