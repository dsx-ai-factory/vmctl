// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package dryrun

import (
	"errors"
	"testing"

	"github.com/nvidia-dev/vmctl/internal/clients/qemu"
)

func TestClientMaintainsRuntimeAndPortState(t *testing.T) {
	client := New(t.TempDir())
	runtime, err := client.Start(t.Context(), qemu.StartRequest{ID: "machine", Name: "node"})
	if err != nil {
		t.Fatal(err)
	}
	target := qemu.Target{ID: "machine", Name: "node", Runtime: runtime}
	forward := qemu.PortForward{ListenAddress: "127.0.0.1", HostPort: 8080, GuestPort: 80, Protocol: "tcp"}
	if err := client.PublishPort(t.Context(), target, forward); err != nil {
		t.Fatal(err)
	}
	if err := client.Pause(t.Context(), target); err != nil {
		t.Fatal(err)
	}
	observation, err := client.Observe(t.Context(), target)
	if err != nil || observation.State != qemu.RuntimePaused {
		t.Fatalf("paused observation = %#v, %v", observation, err)
	}
	if err := client.Resume(t.Context(), target); err != nil {
		t.Fatal(err)
	}
	if err := client.UnpublishPort(t.Context(), target, forward); err != nil {
		t.Fatal(err)
	}
	if err := client.Stop(t.Context(), target); err != nil {
		t.Fatal(err)
	}
	observation, err = client.Observe(t.Context(), target)
	if err != nil || observation.State != qemu.RuntimeStopped {
		t.Fatalf("stopped observation = %#v, %v", observation, err)
	}
	actions := client.Actions()
	want := []qemu.Operation{qemu.OperationStart, qemu.OperationPublishPort, qemu.OperationPause, qemu.OperationObserve, qemu.OperationResume, qemu.OperationUnpublishPort, qemu.OperationStop, qemu.OperationObserve}
	if len(actions) != len(want) {
		t.Fatalf("actions = %#v", actions)
	}
	for index := range want {
		if actions[index].Sequence != index+1 || actions[index].Operation != want[index] {
			t.Fatalf("action %d = %#v, want %s", index, actions[index], want[index])
		}
	}
}

func TestClientInjectsFailuresBeforeAndAfterEffects(t *testing.T) {
	before := errors.New("launch rejected")
	after := errors.New("launcher result was ambiguous")
	client := New(t.TempDir())
	client.AddFault(Fault{Operation: qemu.OperationStart, Occurrence: 1, Point: BeforeEffect, Err: before})
	client.AddFault(Fault{Operation: qemu.OperationStart, Occurrence: 2, Point: AfterEffect, Err: after})
	if _, err := client.Start(t.Context(), qemu.StartRequest{ID: "first"}); !errors.Is(err, before) {
		t.Fatalf("first start error = %v", err)
	}
	if _, ok := client.Machines()["first"]; ok {
		t.Fatal("before-effect failure created a runtime")
	}
	if _, err := client.Start(t.Context(), qemu.StartRequest{ID: "second"}); !errors.Is(err, after) {
		t.Fatalf("second start error = %v", err)
	}
	if machine, ok := client.Machines()["second"]; !ok || machine.State != qemu.RuntimeRunning {
		t.Fatalf("after-effect runtime = %#v, %v", machine, ok)
	}
}

func TestClientInjectsObservationFailure(t *testing.T) {
	cause := errors.New("runtime observation unavailable")
	client := New(t.TempDir())
	client.AddFault(Fault{Operation: qemu.OperationObserve, Occurrence: 1, Err: cause})
	if _, err := client.Observe(t.Context(), qemu.Target{ID: "machine"}); !errors.Is(err, cause) {
		t.Fatalf("observation error = %v", err)
	}
}

func TestClientMutationsConvergeWhenDesiredRuntimeStateAlreadyExists(t *testing.T) {
	client := New(t.TempDir())
	runtime, err := client.Start(t.Context(), qemu.StartRequest{ID: "machine", Name: "node"})
	if err != nil {
		t.Fatal(err)
	}
	target := qemu.Target{ID: "machine", Name: "node", Runtime: runtime}
	forward := qemu.PortForward{ListenAddress: "127.0.0.1", HostPort: 8080, GuestPort: 80, Protocol: "tcp"}
	for _, operation := range []func() error{
		func() error { return client.Pause(t.Context(), target) },
		func() error { return client.Pause(t.Context(), target) },
		func() error { return client.Resume(t.Context(), target) },
		func() error { return client.Resume(t.Context(), target) },
		func() error { return client.PublishPort(t.Context(), target, forward) },
		func() error { return client.PublishPort(t.Context(), target, forward) },
		func() error { return client.UnpublishPort(t.Context(), target, forward) },
		func() error { return client.UnpublishPort(t.Context(), target, forward) },
		func() error { return client.Stop(t.Context(), target) },
		func() error { return client.Stop(t.Context(), target) },
	} {
		if err := operation(); err != nil {
			t.Fatal(err)
		}
	}
}
