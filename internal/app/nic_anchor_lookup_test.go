// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package app

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/NVIDIA/vmctl/internal/domain"
	"github.com/NVIDIA/vmctl/internal/state"
)

func TestDaemonNICAnchorUsesExactNetworkID(t *testing.T) {
	store := state.MustNew(t.TempDir())
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	const selectedID = "10000000-0000-4000-8000-000000000001"
	const shadowID = "20000000-0000-4000-8000-000000000002"
	for _, n := range []domain.Network{
		{ID: shadowID, Name: selectedID, CreatedAt: time.Unix(1, 0)},
		{ID: selectedID, Name: "selected", CreatedAt: time.Unix(2, 0)},
	} {
		if err := store.AddNetwork(t.Context(), n); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.Add(t.Context(), domain.Machine{ID: "vm-id", Name: "vm", State: domain.MachineStopped, NICs: []domain.MachineNIC{{NetworkID: selectedID}}}); err != nil {
		t.Fatal(err)
	}
	var validated string
	r := requestRecovery{store: store, daemonManaged: true, timeout: time.Second,
		recoverMachine: func(context.Context, string) error { return nil },
		validateAnchor: func(_ context.Context, id string) error { validated = id; return nil },
	}
	if err := r.before(t.Context(), recoveryTargets{machines: []string{"vm"}}); err != nil {
		t.Fatal(err)
	}
	if validated != selectedID {
		t.Fatalf("validated network %q, want NIC network %q; a different network's name shadowed its ID", validated, selectedID)
	}
}

func TestDaemonNICAnchorIgnoresUnrelatedInvalidNetwork(t *testing.T) {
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
	if err := store.Add(t.Context(), domain.Machine{ID: "vm-id", Name: "vm", State: domain.MachineStopped, NICs: []domain.MachineNIC{{NetworkID: "selected-id"}}}); err != nil {
		t.Fatal(err)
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
	validated := false
	r := requestRecovery{store: store, daemonManaged: true, timeout: time.Second,
		recoverMachine: func(context.Context, string) error { return nil },
		validateAnchor: func(context.Context, string) error { validated = true; return nil },
	}
	if err := r.before(t.Context(), recoveryTargets{machines: []string{"vm"}}); err != nil {
		t.Fatalf("unrelated malformed network blocked selected VM: %v", err)
	}
	if !validated {
		t.Fatal("selected anchor was not validated")
	}
}
