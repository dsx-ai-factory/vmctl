// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package network

import (
	"errors"
	"strings"
	"testing"
	"time"

	toolip "github.com/awrenn/vm/internal/clients/ip"
	ipdry "github.com/awrenn/vm/internal/clients/ip/dryrun"
	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/identifier"
	"github.com/awrenn/vm/internal/state"
)

func linkTestService(t *testing.T, target ipdry.HostInterface) (*state.Store, LinkService, *ipdry.Client, domain.Network) {
	t.Helper()
	store := state.MustNew(t.TempDir())
	network := exportTestNetwork(t, store)
	services, client := dryServices(store)
	if target.Name != "" {
		client.AddHostInterface(target)
	}
	exports := NewExportService(store, services.Exports)
	exports.NewID = func() (string, error) { return "export-id", nil }
	service := NewLinkService(store, services.Links, exports)
	service.NewID = func() (string, error) { return "link-id", nil }
	service.Now = func() time.Time { return time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC) }
	return store, service, client, network
}

func TestNetworkLinkCreateIsIdempotentAndRemovePreservesTarget(t *testing.T) {
	store, service, client, network := linkTestService(t, ipdry.HostInterface{Name: "admin0", Kind: "veth", MTU: 1500, Up: true})
	created, err := service.Create(t.Context(), network, "admin0")
	if err != nil {
		t.Fatal(err)
	}
	if created.Link.ID != "link-id" || created.Link.Bridge != "vmllinkid" || created.Observed != domain.NetworkLinkRuntimeReady || created.Export == nil {
		t.Fatalf("created link = %#v", created)
	}
	again, err := service.Create(t.Context(), network, "admin0")
	if err != nil || again.Link.ID != created.Link.ID || again.Export == nil || again.Export.ID != created.Export.ID {
		t.Fatalf("idempotent create = %#v, %v", again, err)
	}
	links, err := store.ListNetworkLinks(t.Context())
	if err != nil || len(links) != 1 || links[0].OperationState != domain.NetworkLinkReady {
		t.Fatalf("saved links = %#v, %v", links, err)
	}
	if _, err := service.Remove(t.Context(), network.Name); err != nil {
		t.Fatal(err)
	}
	if links, err := store.ListNetworkLinks(t.Context()); err != nil || len(links) != 0 {
		t.Fatalf("links after removal = %#v, %v", links, err)
	}
	if exports, err := store.ListNetworkExports(t.Context()); err != nil || len(exports) != 0 {
		t.Fatalf("exports after removal = %#v, %v", exports, err)
	}
	target, exists := client.HostInterfaces()["admin0"]
	if !exists || target.Master != "" {
		t.Fatalf("external interface after removal = %#v, exists %t", target, exists)
	}
}

func TestNetworkLinkCreateRejectsRewiringAndTargetReuse(t *testing.T) {
	store, service, client, network := linkTestService(t, ipdry.HostInterface{Name: "admin0", Kind: "veth", MTU: 1500, Up: true})
	client.AddHostInterface(ipdry.HostInterface{Name: "admin1", Kind: "veth", MTU: 1500, Up: true})
	if _, err := service.Create(t.Context(), network, "admin0"); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Create(t.Context(), network, "admin1"); err == nil || !strings.Contains(err.Error(), "already has a managed link") {
		t.Fatalf("rewire error = %v", err)
	}
	other := domain.Network{ID: "other-network", Name: "fabric", Bridge: "vmbfabric", MTU: 1500}
	if err := store.AddNetwork(t.Context(), other); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Create(t.Context(), other, "admin0"); err == nil || !strings.Contains(err.Error(), "already used by a managed link") {
		t.Fatalf("target reuse error = %v", err)
	}
}

func TestNetworkLinkCreateRejectsL3TargetAndRollsBackOwnedState(t *testing.T) {
	store, service, _, network := linkTestService(t, ipdry.HostInterface{Name: "admin0", Kind: "veth", MTU: 1500, Up: true, HasL3: true})
	_, err := service.Create(t.Context(), network, "admin0")
	if err == nil || !strings.Contains(err.Error(), "external interface has an address or route") {
		t.Fatalf("Create() error = %v", err)
	}
	if links, listErr := store.ListNetworkLinks(t.Context()); listErr != nil || len(links) != 0 {
		t.Fatalf("links after failure = %#v, %v", links, listErr)
	}
	if exports, listErr := store.ListNetworkExports(t.Context()); listErr != nil || len(exports) != 0 {
		t.Fatalf("exports after failure = %#v, %v", exports, listErr)
	}
}

func TestNetworkLinkCreateRejectsUnsafeExternalInterfaceStates(t *testing.T) {
	for _, test := range []struct {
		name   string
		target ipdry.HostInterface
		want   string
	}{
		{name: "missing", want: "network link interface is absent"},
		{name: "wrong type", target: ipdry.HostInterface{Name: "admin0", Kind: "bridge", MTU: 1500, Up: true}, want: "not an Ethernet endpoint"},
		{name: "wrong MTU", target: ipdry.HostInterface{Name: "admin0", Kind: "veth", MTU: 9000, Up: true}, want: "MTU is 9000; expected 1500"},
		{name: "down", target: ipdry.HostInterface{Name: "admin0", Kind: "veth", MTU: 1500}, want: "external interface is down"},
		{name: "foreign master", target: ipdry.HostInterface{Name: "admin0", Kind: "veth", MTU: 1500, Up: true, Master: "foreign0"}, want: "attached to master foreign0"},
	} {
		t.Run(test.name, func(t *testing.T) {
			store, service, _, network := linkTestService(t, test.target)
			_, err := service.Create(t.Context(), network, "admin0")
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("Create() error = %v, want %q", err, test.want)
			}
			if links, listErr := store.ListNetworkLinks(t.Context()); listErr != nil || len(links) != 0 {
				t.Fatalf("links after failure = %#v, %v", links, listErr)
			}
			if exports, listErr := store.ListNetworkExports(t.Context()); listErr != nil || len(exports) != 0 {
				t.Fatalf("exports after failure = %#v, %v", exports, listErr)
			}
		})
	}
}

func TestNetworkLinkReconcileFinishesInterruptedRemoval(t *testing.T) {
	store, service, client, network := linkTestService(t, ipdry.HostInterface{Name: "admin0", Kind: "veth", MTU: 1500, Up: true})
	if _, err := service.Create(t.Context(), network, "admin0"); err != nil {
		t.Fatal(err)
	}
	interrupted := errors.New("process stopped after detaching bridge")
	client.AddFault(ipdry.Fault{Operation: toolip.OperationRemoveHostNetworkLink, Point: ipdry.AfterEffect, Err: interrupted})
	if _, err := service.Remove(t.Context(), network.Name); !errors.Is(err, interrupted) {
		t.Fatalf("Remove() error = %v, want interruption", err)
	}
	saved, err := store.NetworkLink(t.Context(), network.ID)
	if err != nil || saved.DesiredState != domain.NetworkLinkAbsent || saved.OperationState != domain.NetworkLinkApplying {
		t.Fatalf("saved interrupted removal = %#v, %v", saved, err)
	}
	result, err := service.Reconcile(t.Context(), network.Name)
	if err != nil || result.Observed != domain.NetworkLinkRuntimeAbsent {
		t.Fatalf("Reconcile() = %#v, %v", result, err)
	}
	if _, err := store.NetworkLink(t.Context(), network.ID); !errors.Is(err, identifier.ErrNotFound) {
		t.Fatalf("link after reconcile error = %v", err)
	}
}

func TestNetworkLinkRefusesToAdoptImperativeExport(t *testing.T) {
	store, service, _, network := linkTestService(t, ipdry.HostInterface{Name: "admin0", Kind: "veth", MTU: 1500, Up: true})
	export := NewExport(network, "existing-export", time.Now())
	export.DesiredState = domain.ExportVisible
	export.OperationState = domain.ExportReady
	if err := store.AddNetworkExport(t.Context(), export); err != nil {
		t.Fatal(err)
	}
	_, err := service.Create(t.Context(), network, "admin0")
	if err == nil || !strings.Contains(err.Error(), "already has an imperative export") {
		t.Fatalf("Create() error = %v", err)
	}
}

func TestNetworkLinkReplacesExplicitlyHiddenExportIdentity(t *testing.T) {
	store, service, _, network := linkTestService(t, ipdry.HostInterface{Name: "admin0", Kind: "veth", MTU: 1500, Up: true})
	export := NewExport(network, "old-export", time.Now())
	export.DesiredState = domain.ExportHidden
	export.OperationState = domain.ExportReady
	if err := store.AddNetworkExport(t.Context(), export); err != nil {
		t.Fatal(err)
	}
	result, err := service.Create(t.Context(), network, "admin0")
	if err != nil {
		t.Fatal(err)
	}
	if result.Export == nil || result.Export.ID != "export-id" {
		t.Fatalf("replacement export = %#v", result.Export)
	}
}
