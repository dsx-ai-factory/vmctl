package lifecycle

import (
	"testing"

	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/state"
)

func TestMachineServiceExposesMachineSpecificTransitions(t *testing.T) {
	store := state.MustNew(t.TempDir())
	if err := store.Add(t.Context(), domain.Machine{ID: "machine-id", Name: "node", State: domain.MachineRunning}); err != nil {
		t.Fatal(err)
	}
	service := NewMachineService(store, nil, &fakeBackend{}, nil)

	frozen, err := service.Freeze(t.Context(), "node")
	if err != nil {
		t.Fatal(err)
	}
	if frozen.State != domain.MachineFrozen {
		t.Fatalf("state = %q, want %q", frozen.State, domain.MachineFrozen)
	}
}
