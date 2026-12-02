// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package reconcile

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	ipdry "github.com/NVIDIA/vmctl/internal/clients/ip/dryrun"
	"github.com/NVIDIA/vmctl/internal/diagnostic"
	"github.com/NVIDIA/vmctl/internal/domain"
	"github.com/NVIDIA/vmctl/internal/state"
)

func TestValidateNetworkUsesExactIDDespiteShadowingName(t *testing.T) {
	store := state.MustNew(t.TempDir())
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	ip := ipdry.New()
	const selectedID = "10000000-0000-4000-8000-000000000001"
	pid, err := ip.StartNamespace(t.Context(), selectedID)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []domain.Network{
		{ID: "shadow-id", Name: selectedID, CreatedAt: time.Unix(1, 0)},
		{ID: selectedID, Name: "selected", CreatedAt: time.Unix(2, 0), NamespacePID: pid, NamespaceProcessStartTime: uint64(pid) + 1, NamespaceHostBootID: "dry-run-host-boot"},
	} {
		if err := store.AddNetwork(t.Context(), n); err != nil {
			t.Fatal(err)
		}
	}
	err = (AnchorReconciler{Store: store, IP: ip}).ValidateNetwork(t.Context(), selectedID)
	if !diagnostic.IsCode(err, diagnostic.CodeConflict) {
		t.Fatalf("ValidateNetwork error = %v; want selected anchor identity conflict", err)
	}
	if !ip.Namespaces()[pid].Alive {
		t.Fatal("validation stopped the selected namespace")
	}
}

func TestValidateNetworkIgnoresUnrelatedInvalidRow(t *testing.T) {
	store := state.MustNew(t.TempDir())
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	for _, n := range []domain.Network{{ID: "selected-id", Name: "selected"}, {ID: "unrelated-id", Name: "unrelated"}} {
		if err := store.AddNetwork(t.Context(), n); err != nil {
			t.Fatal(err)
		}
	}
	db, err := sql.Open("sqlite", filepath.Join(store.Dir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	}()
	if _, err := db.ExecContext(t.Context(), "UPDATE networks SET created_at = ? WHERE id = ?", "invalid timestamp", "unrelated-id"); err != nil {
		t.Fatal(err)
	}
	if err := (AnchorReconciler{Store: store, IP: ipdry.New()}).ValidateNetwork(t.Context(), "selected-id"); err != nil {
		t.Fatalf("unrelated invalid row blocked selected anchor validation: %v", err)
	}
}
