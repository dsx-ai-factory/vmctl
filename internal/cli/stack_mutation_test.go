// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	toolqemu "github.com/awrenn/vm/internal/clients/qemu"
	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/identifier"
)

func TestStackMutationConvergesAcrossExpansionContractionAndOrphanCleanup(t *testing.T) {
	fixture := newDryToolFixture(t)
	defer closeTestStore(t, fixture.store)
	fixture.run(t, "build", "-t", "demo/base", fixture.buildDir)

	stackPath := filepath.Join(t.TempDir(), "vm.yaml")
	writeStack := func(data string) {
		t.Helper()
		if err := os.WriteFile(stackPath, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	initial := `name: mutation
networks:
  control: {}
vms:
  controller:
    image: demo/base
    nics: [{network: control}]
`
	expanded := `name: mutation
networks:
  control: {}
  data: {}
vms:
  controller:
    image: demo/base
    nics: [{network: control}, {network: data}]
  worker:
    image: demo/base
    nics: [{network: data}]
    depends_on: [controller]
`
	contracted := `name: mutation
networks:
  control: {}
vms:
  controller:
    image: demo/base
    nics: [{network: control}]
`

	writeStack(initial)
	fixture.run(t, "stack", "up", "-f", stackPath)
	controller, err := fixture.store.Resolve(t.Context(), "controller")
	if err != nil || controller.State != domain.MachineRunning || len(controller.NICs) != 1 {
		t.Fatalf("initial controller = %#v, %v", controller, err)
	}
	control, err := fixture.store.ResolveNetwork(t.Context(), "control")
	if err != nil || control.Stack != "mutation" {
		t.Fatalf("initial control network = %#v, %v", control, err)
	}
	initialControllerID, initialControlID := controller.ID, control.ID
	initialQEMUActions := len(fixture.qemu.Actions())
	fixture.run(t, "stack", "up", "-f", stackPath)
	if got := len(fixture.qemu.Actions()); got != initialQEMUActions {
		t.Fatalf("idempotent initial apply added QEMU actions: got %d, want %d", got, initialQEMUActions)
	}

	writeStack(expanded)
	fixture.run(t, "stack", "up", "-f", stackPath)
	controller, err = fixture.store.Resolve(t.Context(), "controller")
	if err != nil || controller.ID != initialControllerID || controller.State != domain.MachineRunning ||
		len(controller.NICs) != 2 || controller.NICs[0].NetworkName != "control" || controller.NICs[1].NetworkName != "data" {
		t.Fatalf("expanded controller = %#v, %v", controller, err)
	}
	control, err = fixture.store.ResolveNetwork(t.Context(), "control")
	if err != nil || control.ID != initialControlID {
		t.Fatalf("expanded control network = %#v, %v; want stable ID %s", control, err, initialControlID)
	}
	worker, err := fixture.store.Resolve(t.Context(), "worker")
	if err != nil || worker.Stack != "mutation" || worker.State != domain.MachineRunning ||
		len(worker.NICs) != 1 || worker.NICs[0].NetworkName != "data" {
		t.Fatalf("expanded worker = %#v, %v", worker, err)
	}
	data, err := fixture.store.ResolveNetwork(t.Context(), "data")
	if err != nil || data.Stack != "mutation" {
		t.Fatalf("expanded data network = %#v, %v", data, err)
	}
	actions := fixture.qemu.Actions()
	if len(actions) < 2 || actions[len(actions)-2].Operation != toolqemu.OperationAttachNIC ||
		actions[len(actions)-1].Operation != toolqemu.OperationStart {
		t.Fatalf("expanded QEMU actions = %#v, want live attach then worker start", actions)
	}
	expandedQEMUActions := len(actions)
	fixture.run(t, "stack", "up", "-f", stackPath)
	if got := len(fixture.qemu.Actions()); got != expandedQEMUActions {
		t.Fatalf("idempotent expanded apply added QEMU actions: got %d, want %d", got, expandedQEMUActions)
	}

	writeStack(contracted)
	stdout, stderr, code := fixture.invoke(t, "stack", "up", "-f", stackPath)
	if code != 2 || stdout != "" ||
		!strings.Contains(stderr, "stack network changes require guest restart confirmation") ||
		!strings.Contains(stderr, "guests requiring restart:\n    controller") ||
		!strings.Contains(stderr, "--force") {
		t.Fatalf("unauthorized contraction = code %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	controller, err = fixture.store.Resolve(t.Context(), "controller")
	if err != nil || len(controller.NICs) != 2 || len(fixture.qemu.Actions()) != expandedQEMUActions {
		t.Fatalf("rejected contraction changed runtime: controller=%#v err=%v actions=%#v", controller, err, fixture.qemu.Actions())
	}

	fixture.run(t, "stack", "up", "--force", "-f", stackPath)
	controller, err = fixture.store.Resolve(t.Context(), "controller")
	if err != nil || controller.ID != initialControllerID || controller.State != domain.MachineRunning ||
		len(controller.NICs) != 1 || controller.NICs[0].NetworkName != "control" {
		t.Fatalf("contracted controller = %#v, %v", controller, err)
	}
	if workerAfter, resolveErr := fixture.store.Resolve(t.Context(), "worker"); resolveErr != nil || workerAfter.ID != worker.ID {
		t.Fatalf("stack up pruned omitted worker = %#v, %v", workerAfter, resolveErr)
	}
	if dataAfter, resolveErr := fixture.store.ResolveNetwork(t.Context(), "data"); resolveErr != nil || dataAfter.ID != data.ID {
		t.Fatalf("stack up pruned omitted data network = %#v, %v", dataAfter, resolveErr)
	}
	actions = fixture.qemu.Actions()
	if len(actions) < 2 || actions[len(actions)-2].Operation != toolqemu.OperationKill ||
		actions[len(actions)-1].Operation != toolqemu.OperationStart {
		t.Fatalf("contracted QEMU actions = %#v, want forced controller recycle", actions)
	}
	contractedQEMUActions := len(actions)
	fixture.run(t, "stack", "up", "--force", "-f", stackPath)
	if got := len(fixture.qemu.Actions()); got != contractedQEMUActions {
		t.Fatalf("idempotent contracted apply added QEMU actions: got %d, want %d", got, contractedQEMUActions)
	}

	foreign := domain.Machine{ID: "foreign-machine-id", Name: "foreign", Stack: "other", State: domain.MachineStopped}
	if err := fixture.store.Add(t.Context(), foreign); err != nil {
		t.Fatal(err)
	}
	foreignNetwork := domain.Network{ID: "foreign-network-id", Name: "foreign-network", Stack: "other", MTU: 1500}
	if err := fixture.store.AddNetwork(t.Context(), foreignNetwork); err != nil {
		t.Fatal(err)
	}

	_, stderr, code = fixture.invoke(t, "stack", "down", "-f", stackPath)
	if code != 0 ||
		!strings.Contains(stderr, "warning: stack has retained orphan resources") ||
		!strings.Contains(stderr, "machines: worker") ||
		!strings.Contains(stderr, "networks: data") {
		t.Fatalf("contracted stack down = code %d, stderr %q", code, stderr)
	}
	if _, err := fixture.store.Resolve(t.Context(), "controller"); !errors.Is(err, identifier.ErrNotFound) {
		t.Fatalf("declared controller remains after stack down: %v", err)
	}
	if _, err := fixture.store.ResolveNetwork(t.Context(), "control"); !errors.Is(err, identifier.ErrNotFound) {
		t.Fatalf("declared control network remains after stack down: %v", err)
	}
	if orphan, err := fixture.store.Resolve(t.Context(), "worker"); err != nil || orphan.ID != worker.ID {
		t.Fatalf("omitted worker was not retained = %#v, %v", orphan, err)
	}
	if orphan, err := fixture.store.ResolveNetwork(t.Context(), "data"); err != nil || orphan.ID != data.ID {
		t.Fatalf("omitted data network was not retained = %#v, %v", orphan, err)
	}

	fixture.run(t, "stack", "down", "--remove-orphans", "-f", stackPath)
	if _, err := fixture.store.Resolve(t.Context(), "worker"); !errors.Is(err, identifier.ErrNotFound) {
		t.Fatalf("orphan worker remains after explicit cleanup: %v", err)
	}
	if _, err := fixture.store.ResolveNetwork(t.Context(), "data"); !errors.Is(err, identifier.ErrNotFound) {
		t.Fatalf("orphan data network remains after explicit cleanup: %v", err)
	}
	if saved, err := fixture.store.Resolve(t.Context(), foreign.ID); err != nil || saved.ID != foreign.ID {
		t.Fatalf("foreign machine changed during stack cleanup = %#v, %v", saved, err)
	}
	if saved, err := fixture.store.ResolveNetwork(t.Context(), foreignNetwork.ID); err != nil || saved.ID != foreignNetwork.ID {
		t.Fatalf("foreign network changed during stack cleanup = %#v, %v", saved, err)
	}
	if actions := fixture.packer.Actions(); len(actions) != 1 {
		t.Fatalf("stack mutations rebuilt the existing image: %#v", actions)
	}
}
