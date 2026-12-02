// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package state

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/NVIDIA/vmctl/internal/diagnostic"
	"github.com/NVIDIA/vmctl/internal/domain"
	"github.com/NVIDIA/vmctl/internal/identifier"
)

func TestNetworkByIDReadsOnlyExactSelectedRecord(t *testing.T) {
	store := MustNew(t.TempDir())
	t.Cleanup(func() { closeTestResource(t, store) })
	selected := domain.Network{ID: "ab000000-0000-4000-8000-000000000001", Name: "selected", Bridge: "vmbr-test", MTU: 1500, NamespacePID: 4242, NamespaceProcessStartTime: 73, NamespaceHostBootID: "boot", CreatedAt: time.Unix(2, 0).UTC(), Stack: "lab"}
	selected.Options.ForwardLLDP = true
	for _, n := range []domain.Network{
		{ID: "shadow-id", Name: selected.ID, CreatedAt: time.Unix(1, 0).UTC()},
		selected,
		{ID: "unrelated-id", Name: "unrelated", CreatedAt: time.Unix(3, 0).UTC()},
	} {
		if err := store.AddNetwork(t.Context(), n); err != nil {
			t.Fatal(err)
		}
	}
	db, err := store.database(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), "UPDATE networks SET created_at = ? WHERE id = ?", "invalid timestamp", "unrelated-id"); err != nil {
		t.Fatal(err)
	}
	got, err := store.NetworkByID(t.Context(), selected.ID)
	if err != nil || !reflect.DeepEqual(got, selected) {
		t.Fatalf("NetworkByID = %+v, %v; want %+v", got, err, selected)
	}
	for _, target := range []string{selected.Name, selected.ID[:12], strings.ToUpper(selected.ID), "missing"} {
		_, err := store.NetworkByID(t.Context(), target)
		if !errors.Is(err, identifier.ErrNotFound) || !diagnostic.IsCode(err, diagnostic.CodeNotFound) {
			t.Fatalf("NetworkByID(%q) = %v; want exact-ID not found", target, err)
		}
		want := "network not found\n  requested network: " + target + "\n  hint: run 'vm network list' to see available networks"
		if err.Error() != want {
			t.Fatalf("diagnostic = %q; want %q", err.Error(), want)
		}
	}
	if _, err := db.ExecContext(t.Context(), "UPDATE networks SET created_at = ? WHERE id = ?", "invalid timestamp", selected.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.NetworkByID(t.Context(), selected.ID); !errors.Is(err, errInvalidStateRow) {
		t.Fatalf("invalid selected record error = %v", err)
	}
}
