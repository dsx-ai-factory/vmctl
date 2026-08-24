// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"

	toolip "github.com/awrenn/vm/internal/clients/ip"
	ipdry "github.com/awrenn/vm/internal/clients/ip/dryrun"
	wgdry "github.com/awrenn/vm/internal/clients/wireguard/dryrun"
	"github.com/awrenn/vm/internal/domain"
	vmnetwork "github.com/awrenn/vm/internal/network"
	"github.com/awrenn/vm/internal/state"
)

func TestCLINetworkExportLifecycleUsesDryIPWithRealState(t *testing.T) {
	store := state.MustNew(t.TempDir())
	defer closeTestStore(t, store)
	network := domain.Network{ID: "network-id", Name: "provisioning", Bridge: "vmbnetwork", MTU: 1500, CreatedAt: time.Now().UTC()}
	if err := store.AddNetwork(t.Context(), network); err != nil {
		t.Fatal(err)
	}
	client := ipdry.New()
	runtimes := vmnetwork.NewRuntimeServicesWithClients(store, client, wgdry.New())

	for _, command := range [][]string{{"network", "export", network.Name}, {"network", "unexport", network.Name}} {
		var stdout, stderr bytes.Buffer
		cli := newTestCLI(&stdout, &stderr)
		cli.Store, cli.Network, cli.NetworkExports, cli.Reconciler = store, runtimes.Attachments, runtimes.Exports, nil
		if code := cli.Run(t.Context(), command); code != 0 || stderr.Len() != 0 {
			t.Fatalf("vm %v = code %d, stdout %q, stderr %q", command, code, stdout.String(), stderr.String())
		}
	}
	export, err := store.NetworkExport(t.Context(), network.ID)
	if err != nil {
		t.Fatal(err)
	}
	if export.DesiredState != domain.ExportHidden || export.OperationState != domain.ExportReady {
		t.Fatalf("saved export = %#v", export)
	}
	for _, operation := range []toolip.Operation{
		toolip.OperationStartNamespace, toolip.OperationEnsureBridge,
		toolip.OperationPublishExport, toolip.OperationHideExport, toolip.OperationStopNamespace,
	} {
		if !hasIPAction(client.Actions(), operation) {
			t.Fatalf("IP actions missing %s: %#v", operation, client.Actions())
		}
	}
}

func TestCLIIPFailureBeforeEffectRollsBackIntentAndNamespace(t *testing.T) {
	store := state.MustNew(t.TempDir())
	defer closeTestStore(t, store)
	network := domain.Network{ID: "network-id", Name: "provisioning", Bridge: "vmbnetwork", MTU: 1500, CreatedAt: time.Now().UTC()}
	if err := store.AddNetwork(t.Context(), network); err != nil {
		t.Fatal(err)
	}
	client := ipdry.New()
	client.AddFault(ipdry.Fault{Operation: toolip.OperationPublishExport, Point: ipdry.BeforeEffect, Err: errors.New("simulated veth failure")})
	var stdout, stderr bytes.Buffer
	cli := newTestCLI(&stdout, &stderr)
	cli.Store = store
	runtimes := vmnetwork.NewRuntimeServicesWithClients(store, client, wgdry.New())
	cli.Network, cli.NetworkExports = runtimes.Attachments, runtimes.Exports
	cli.Reconciler = nil
	if code := cli.Run(t.Context(), []string{"network", "export", network.Name}); code == 0 || stdout.Len() != 0 || !strings.Contains(stderr.String(), "network export failed") {
		t.Fatalf("failed export = code %d, stdout %q, stderr %q", code, stdout.String(), stderr.String())
	}
	if exports, err := store.ListNetworkExports(t.Context()); err != nil || len(exports) != 0 {
		t.Fatalf("exports after failed publication = %#v, %v", exports, err)
	}
	current, err := store.ResolveNetwork(t.Context(), network.ID)
	if err != nil || current.NamespacePID != 0 {
		t.Fatalf("network after failed publication = %#v, %v", current, err)
	}
	for _, namespace := range client.Namespaces() {
		if namespace.Alive {
			t.Fatalf("namespace retained after failed publication: %#v", client.Namespaces())
		}
	}
}

func hasIPAction(actions []toolip.Action, operation toolip.Operation) bool {
	for _, action := range actions {
		if action.Operation == operation {
			return true
		}
	}
	return false
}
