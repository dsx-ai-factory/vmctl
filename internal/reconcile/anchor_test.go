// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package reconcile

import (
	"strings"
	"testing"

	ipdry "github.com/nvidia-dev/vmctl/internal/clients/ip/dryrun"
	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/internal/state"
)

func TestAnchorReconcilerClearsProvenDeadNamespace(t *testing.T) {
	store := state.MustNew(t.TempDir())
	network := domain.Network{ID: "network-id", Name: "lab", NamespacePID: 4242, NamespaceProcessStartTime: 42, NamespaceHostBootID: "old-boot"}
	if err := store.AddNetwork(t.Context(), network); err != nil {
		t.Fatal(err)
	}
	if err := (AnchorReconciler{Store: store, IP: ipdry.New()}).Reconcile(t.Context()); err != nil {
		t.Fatal(err)
	}
	current, err := store.ResolveNetwork(t.Context(), network.ID)
	if err != nil || current.NamespacePID != 0 || current.NamespaceProcessStartTime != 0 || current.NamespaceHostBootID != "" {
		t.Fatalf("network = %#v, %v", current, err)
	}
}

func TestAnchorReconcilerBackfillsLiveLegacyIdentity(t *testing.T) {
	store := state.MustNew(t.TempDir())
	ip := ipdry.New()
	pid, err := ip.StartNamespace(t.Context(), "network-id")
	if err != nil {
		t.Fatal(err)
	}
	network := domain.Network{ID: "network-id", Name: "lab", NamespacePID: pid}
	if err := store.AddNetwork(t.Context(), network); err != nil {
		t.Fatal(err)
	}
	if err := store.Add(t.Context(), domain.Machine{
		ID: "machine-id", Name: "node", State: domain.MachineRunning,
		Runtime: &domain.Runtime{NICs: []domain.RuntimeNIC{{NetworkID: network.ID, NamespacePID: pid}}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := (AnchorReconciler{Store: store, IP: ip}).Reconcile(t.Context()); err != nil {
		t.Fatal(err)
	}
	current, err := store.ResolveNetwork(t.Context(), network.ID)
	if err != nil || current.NamespaceProcessStartTime != uint64(pid) || current.NamespaceHostBootID != "dry-run-host-boot" {
		t.Fatalf("network = %#v, %v", current, err)
	}
}

func TestAnchorReconcilerStopsValidatedUnusedNamespace(t *testing.T) {
	store := state.MustNew(t.TempDir())
	ip := ipdry.New()
	pid, err := ip.StartNamespace(t.Context(), "network-id")
	if err != nil {
		t.Fatal(err)
	}
	network := domain.Network{
		ID: "network-id", Name: "lab", NamespacePID: pid,
		NamespaceProcessStartTime: uint64(pid), NamespaceHostBootID: "dry-run-host-boot",
	}
	if err := store.AddNetwork(t.Context(), network); err != nil {
		t.Fatal(err)
	}
	if err := (AnchorReconciler{Store: store, IP: ip}).Reconcile(t.Context()); err != nil {
		t.Fatal(err)
	}
	current, err := store.ResolveNetwork(t.Context(), network.ID)
	if err != nil || current.NamespacePID != 0 {
		t.Fatalf("network = %#v, %v", current, err)
	}
	if ip.Namespaces()[pid].Alive {
		t.Fatal("unused namespace anchor remained alive")
	}
}

func TestAnchorReconcilerPreservesIdentityConflict(t *testing.T) {
	store := state.MustNew(t.TempDir())
	ip := ipdry.New()
	pid, err := ip.StartNamespace(t.Context(), "network-id")
	if err != nil {
		t.Fatal(err)
	}
	network := domain.Network{ID: "network-id", Name: "lab", NamespacePID: pid, NamespaceProcessStartTime: 999, NamespaceHostBootID: "dry-run-host-boot"}
	if err := store.AddNetwork(t.Context(), network); err != nil {
		t.Fatal(err)
	}
	err = (AnchorReconciler{Store: store, IP: ip}).Reconcile(t.Context())
	if err == nil || !strings.Contains(err.Error(), "process identity does not match") {
		t.Fatalf("Reconcile() error = %v", err)
	}
	current, resolveErr := store.ResolveNetwork(t.Context(), network.ID)
	if resolveErr != nil || current.NamespaceProcessStartTime != 999 {
		t.Fatalf("conflicting network = %#v, %v", current, resolveErr)
	}
}
