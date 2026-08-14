package reconcile

import (
	"context"
	"testing"

	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/state"
)

type recordingNetwork struct{ released [][]domain.NetworkAttachment }

func (n *recordingNetwork) Prepare(context.Context, domain.Machine) ([]domain.NetworkAttachment, error) {
	return nil, nil
}
func (n *recordingNetwork) Release(_ context.Context, attachments []domain.NetworkAttachment) error {
	n.released = append(n.released, attachments)
	return nil
}
func (n *recordingNetwork) Destroy(context.Context, domain.Network) error { return nil }

func TestReconcileStopsStaleMachinesAndCleansRuntime(t *testing.T) {
	store := state.New(t.TempDir())
	for _, machine := range []domain.Machine{
		{ID: "alive", Name: "alive", State: domain.MachineRunning, Runtime: &domain.Runtime{PIDFile: "/alive.pid", Tap: "vmtalive"}},
		{ID: "dead", Name: "dead", State: domain.MachineRunning, Runtime: &domain.Runtime{PIDFile: "/dead.pid", NICs: []domain.RuntimeNIC{
			{NetworkID: "admin", Tap: "vmtdeadadmin"}, {NetworkID: "data", Tap: "vmtdeaddata"},
		}}},
	} {
		if err := store.Add(machine); err != nil {
			t.Fatal(err)
		}
	}
	network := &recordingNetwork{}
	reconciler := Reconciler{
		Store: store, Network: network,
		Alive: func(machine domain.Machine) bool { return machine.ID == "alive" },
	}
	if err := reconciler.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(network.released) != 1 || len(network.released[0]) != 2 || network.released[0][0].Tap != "vmtdeadadmin" || network.released[0][1].Tap != "vmtdeaddata" {
		t.Fatalf("released = %#v", network.released)
	}
	dead, err := store.Resolve("dead")
	if err != nil || dead.State != domain.MachineStopped || dead.Runtime != nil {
		t.Fatalf("dead = %#v, %v", dead, err)
	}
	alive, err := store.Resolve("alive")
	if err != nil || alive.State != domain.MachineRunning || alive.Runtime == nil {
		t.Fatalf("alive = %#v, %v", alive, err)
	}
}
