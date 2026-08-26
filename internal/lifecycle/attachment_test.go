// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/internal/state"
)

type attachmentNetwork struct {
	events *[]string
}

func (n attachmentNetwork) Prepare(_ context.Context, machine domain.Machine) (domain.NetworkAttachment, error) {
	*n.events = append(*n.events, "prepare-all-networks")
	result := domain.NetworkAttachment{}
	for _, nic := range machine.NICs {
		result.NICs = append(result.NICs, domain.NICAttachment{
			AttachmentID: nic.AttachmentID, Slot: nic.Slot, NetworkID: nic.NetworkID, Tap: "tap-" + nic.NetworkName,
		})
	}
	return result, nil
}

func (n attachmentNetwork) Release(_ context.Context, _ domain.NetworkAttachment) error {
	*n.events = append(*n.events, "release-all-networks")
	return nil
}

func (attachmentNetwork) Destroy(context.Context, domain.Network) error { return nil }

func (n attachmentNetwork) PrepareNIC(_ context.Context, _ domain.Machine, nic domain.MachineNIC) (domain.NICAttachment, error) {
	*n.events = append(*n.events, "prepare-network")
	return domain.NICAttachment{
		AttachmentID: nic.AttachmentID, Slot: nic.Slot, NetworkID: nic.NetworkID,
		Tap: "tap-" + nic.NetworkName, NamespacePID: 4242,
	}, nil
}

func (n attachmentNetwork) ReleaseNIC(_ context.Context, _ domain.NICAttachment) error {
	*n.events = append(*n.events, "release-network")
	return nil
}

func TestStoppedNetworkAttachmentUsesStableLowestAvailableSlot(t *testing.T) {
	store := state.MustNew(t.TempDir())
	machine := domain.Machine{
		ID: "machine-id", Name: "node", State: domain.MachineStopped, MaxNICSlots: 8,
		NICs: []domain.MachineNIC{
			{AttachmentID: "admin-id", Slot: 0, NetworkID: "admin-id", NetworkName: "admin", MAC: "02:00:00:00:00:01"},
			{AttachmentID: "storage-id", Slot: 2, NetworkID: "storage-id", NetworkName: "storage", MAC: "02:00:00:00:00:03"},
		},
	}
	if err := store.Add(t.Context(), machine); err != nil {
		t.Fatal(err)
	}
	service := NewMachineService(store, nil, &fakeBackend{}, attachmentNetwork{events: new([]string)})
	updated, err := service.AttachNetwork(t.Context(), machine.ID, domain.MachineNIC{
		NetworkID: "data-id", NetworkName: "data", MAC: "02:00:00:00:00:02",
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := updated.NICs[2]; got.AttachmentID != "data-id" || got.Slot != 1 {
		t.Fatalf("attached NIC = %#v, want stable identity data-id in slot 1", got)
	}
	updated, err = service.DetachNetwork(t.Context(), machine.ID, "data-id", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(updated.NICs) != 2 || updated.State != domain.MachineStopped {
		t.Fatalf("stopped detach = %#v", updated)
	}
}

func TestRunningAttachPersistsAttachedRuntimePhase(t *testing.T) {
	store := state.MustNew(t.TempDir())
	machine := domain.Machine{
		ID: "machine-id", Name: "node", State: domain.MachineRunning, MaxNICSlots: 8,
		Runtime: &domain.Runtime{
			QMPPath: "/qmp", BootID: "boot", NetworkTopologyVersion: 1, MaxNICSlots: 8,
		},
	}
	if err := store.Add(t.Context(), machine); err != nil {
		t.Fatal(err)
	}
	var networkEvents []string
	backend := &fakeBackend{}
	service := NewMachineService(store, nil, backend, attachmentNetwork{events: &networkEvents})
	updated, err := service.AttachNetwork(t.Context(), machine.ID, domain.MachineNIC{
		NetworkID: "data-id", NetworkName: "data", MAC: "02:00:00:00:00:02", IP: "10.80.0.12/24",
	})
	if err != nil {
		t.Fatal(err)
	}
	if join(backend.commands) != "attach-network" || len(networkEvents) != 1 || networkEvents[0] != "prepare-network" {
		t.Fatalf("backend/network events = %q/%#v", join(backend.commands), networkEvents)
	}
	if len(updated.NICs) != 1 || len(updated.Runtime.NICs) != 1 || updated.Runtime.NICs[0].Phase != domain.RuntimeNICAttached {
		t.Fatalf("attached machine = %#v", updated)
	}
}

func TestRunningDetachRecyclesGuestAndForceSelectsKill(t *testing.T) {
	for _, test := range []struct {
		name  string
		force bool
		want  string
	}{{name: "graceful", want: "stop,start"}, {name: "forced", force: true, want: "kill,start"}} {
		t.Run(test.name, func(t *testing.T) {
			store := state.MustNew(t.TempDir())
			machine := domain.Machine{
				ID: "machine-id", Name: "node", State: domain.MachineRunning, MaxNICSlots: 8,
				NICs: []domain.MachineNIC{
					{NetworkID: "admin-id", NetworkName: "admin", MAC: "02:00:00:00:00:01"},
					{NetworkID: "data-id", NetworkName: "data", MAC: "02:00:00:00:00:02"},
				},
				Runtime: &domain.Runtime{QMPPath: "/qmp", BootID: "boot", NetworkTopologyVersion: 1, MaxNICSlots: 8},
			}
			if err := store.Add(t.Context(), machine); err != nil {
				t.Fatal(err)
			}
			var networkEvents []string
			backend := &fakeBackend{}
			service := NewMachineService(store, nil, backend, attachmentNetwork{events: &networkEvents})
			updated, err := service.DetachNetwork(t.Context(), machine.ID, "data-id", test.force)
			if err != nil {
				t.Fatal(err)
			}
			if join(backend.commands) != test.want {
				t.Fatalf("backend commands = %q, want %q", join(backend.commands), test.want)
			}
			if len(updated.NICs) != 1 || updated.NICs[0].NetworkID != "admin-id" || updated.State != domain.MachineRunning {
				t.Fatalf("detached machine = %#v", updated)
			}
		})
	}
}

func TestStackManagedMachineRejectsImperativeAttachment(t *testing.T) {
	store := state.MustNew(t.TempDir())
	if err := store.Add(t.Context(), domain.Machine{ID: "machine-id", Name: "node", Stack: "demo", State: domain.MachineStopped}); err != nil {
		t.Fatal(err)
	}
	service := NewMachineService(store, nil, &fakeBackend{}, attachmentNetwork{events: new([]string)})
	_, err := service.AttachNetwork(t.Context(), "node", domain.MachineNIC{NetworkID: "data-id", NetworkName: "data"})
	want := "stack-managed machine network attachments cannot be changed directly\n" +
		"  machine: node\n" +
		"  stack: demo\n" +
		"  hint: edit the stack configuration and redeploy it"
	if err == nil || err.Error() != want {
		t.Fatalf("AttachNetwork error = %q, want %q", err, want)
	}
}

func TestStackNetworkEffectsRequireExactOwnerAndStoppedSnapshot(t *testing.T) {
	store := state.MustNew(t.TempDir())
	admin := domain.MachineNIC{AttachmentID: "admin-id", Slot: 0, NetworkID: "admin-id", NetworkName: "admin", MAC: "02:00:00:00:00:01"}
	machine := domain.Machine{
		ID: "machine-id", Name: "node", Stack: "demo", State: domain.MachineStopped, MaxNICSlots: 8,
		NICs: []domain.MachineNIC{admin},
	}
	if err := store.Add(t.Context(), machine); err != nil {
		t.Fatal(err)
	}
	service := NewMachineService(store, nil, &fakeBackend{}, attachmentNetwork{events: new([]string)})
	desired := []domain.MachineNIC{
		admin,
		{AttachmentID: "data-id", Slot: 1, NetworkID: "data-id", NetworkName: "data", MAC: "02:00:00:00:00:02"},
	}
	if _, err := service.UpdateStackNetworks(t.Context(), machine.ID, "other", machine.NICs, desired); err == nil || !strings.Contains(err.Error(), "ownership changed") {
		t.Fatalf("wrong-owner update error = %v", err)
	}
	updated, err := service.UpdateStackNetworks(t.Context(), machine.ID, "demo", machine.NICs, desired)
	if err != nil {
		t.Fatal(err)
	}
	if len(updated.NICs) != 2 || updated.NICs[0] != admin || updated.NICs[1] != desired[1] {
		t.Fatalf("updated stack NICs = %#v", updated.NICs)
	}
	if _, err := service.UpdateStackNetworks(t.Context(), machine.ID, "demo", machine.NICs, desired); err == nil || !strings.Contains(err.Error(), "changed during stack reconciliation") {
		t.Fatalf("stale-snapshot update error = %v", err)
	}
}

func TestFailedLiveAttachRetainsPreparedStateForRestartReconciliation(t *testing.T) {
	store := state.MustNew(t.TempDir())
	machine := domain.Machine{
		ID: "machine-id", Name: "node", Arch: "x86_64", State: domain.MachineRunning, MaxNICSlots: 8,
		Runtime: &domain.Runtime{QMPPath: "/qmp", BootID: "boot", NetworkTopologyVersion: 1, MaxNICSlots: 8},
	}
	if err := store.Add(t.Context(), machine); err != nil {
		t.Fatal(err)
	}
	cause := errors.New("QMP disconnected")
	backend := &fakeBackend{attachErr: cause}
	service := NewMachineService(store, nil, backend, attachmentNetwork{events: new([]string)})
	_, err := service.AttachNetwork(t.Context(), machine.ID, domain.MachineNIC{NetworkID: "data-id", NetworkName: "data"})
	if !errors.Is(err, cause) || !strings.Contains(err.Error(), "saved attachment phase: prepared") || !strings.Contains(err.Error(), "stop and start node") {
		t.Fatalf("AttachNetwork error = %v", err)
	}
	saved, resolveErr := store.Resolve(t.Context(), machine.ID)
	if resolveErr != nil {
		t.Fatal(resolveErr)
	}
	if len(saved.NICs) != 1 || len(saved.Runtime.NICs) != 1 || saved.Runtime.NICs[0].Phase != domain.RuntimeNICPrepared {
		t.Fatalf("saved machine after interrupted attach = %#v", saved)
	}
}

func TestDetachRestartFailureLeavesDetachedMachineStopped(t *testing.T) {
	store := state.MustNew(t.TempDir())
	machine := domain.Machine{
		ID: "machine-id", Name: "node", State: domain.MachineRunning, MaxNICSlots: 8,
		NICs:    []domain.MachineNIC{{NetworkID: "data-id", NetworkName: "data", MAC: "02:00:00:00:00:02"}},
		Runtime: &domain.Runtime{QMPPath: "/qmp", BootID: "boot", NetworkTopologyVersion: 1, MaxNICSlots: 8},
	}
	if err := store.Add(t.Context(), machine); err != nil {
		t.Fatal(err)
	}
	cause := errors.New("restart failed")
	backend := &fakeBackend{startErr: cause}
	service := NewMachineService(store, nil, backend, attachmentNetwork{events: new([]string)})
	_, err := service.DetachNetwork(t.Context(), machine.ID, "data-id", false)
	if !errors.Is(err, cause) || !strings.Contains(err.Error(), "network was detached but machine could not be restarted") || !strings.Contains(err.Error(), "saved state: stopped") || !strings.Contains(err.Error(), "vm start node") {
		t.Fatalf("DetachNetwork error = %v", err)
	}
	saved, resolveErr := store.Resolve(t.Context(), machine.ID)
	if resolveErr != nil {
		t.Fatal(resolveErr)
	}
	if saved.State != domain.MachineStopped || len(saved.NICs) != 0 || saved.Runtime != nil {
		t.Fatalf("saved machine after restart failure = %#v", saved)
	}
}
