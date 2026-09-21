// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package devicelifecycle

import (
	"context"
	"errors"
	"net"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nvidia-dev/vmctl/internal/devicecore/lifecycleclient"
	"github.com/nvidia-dev/vmctl/internal/devicecore/transport"
	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/internal/lifecyclewire"
	"github.com/nvidia-dev/vmctl/internal/state"
	"github.com/nvidia-dev/vmctl/internal/vmdconfig"
	"github.com/nvidia-dev/vmctl/pkg/device"
)

func nativeStore(t *testing.T) (*state.Store, domain.VirtualDevice) {
	t.Helper()
	directory, err := os.MkdirTemp("", "vmlife-")
	if err != nil {
		t.Fatal(err)
	}
	store := state.MustNew(directory)
	t.Cleanup(func() {
		if err := errors.Join(store.Close(), os.RemoveAll(directory)); err != nil {
			t.Error(err)
		}
	})
	d := domain.VirtualDevice{ID: "power", Name: "board/power", Stack: "board", Descriptor: domain.DeviceDescriptor{ABI: 2, Name: "fixture", Ports: map[string]device.PCIInterface{"host": {}, "chip": {}}}, Ports: []domain.DevicePort{{Name: "host", BindingID: "host-binding", Policy: transport.Config{BindingID: "host-binding"}}, {Name: "chip", BindingID: "chip-binding", Policy: transport.Config{BindingID: "chip-binding"}}}}
	if err := store.AddDevice(t.Context(), d); err != nil {
		t.Fatal(err)
	}
	for _, p := range d.Ports {
		grant := "observe"
		if p.Name == "chip" {
			grant = "ensure_on"
		}
		m := domain.Machine{ID: p.Name, Name: p.Name, Stack: d.Stack, State: domain.MachineStopped, Devices: []domain.DeviceAttachment{{Name: "board_power", DeviceID: d.ID, Source: d.Name, Port: p.Name, Lifecycle: []string{grant}}}}
		if p.Name == "host" {
			m.State = domain.MachineRunning
			m.Runtime = &domain.Runtime{Generation: "generation", Phase: domain.RuntimeRunning}
		}
		if err := store.Add(t.Context(), m); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.SetStackDeviceLifecycle(t.Context(), d.Stack, true); err != nil {
		t.Fatal(err)
	}
	devices, err := store.ListDevices(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return store, devices[0]
}

func connectNative(t *testing.T, store *state.Store, d domain.VirtualDevice, ensure EnsureFunc) device.LifecycleServices {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	service := &Service{Open: func(string, vmdconfig.VMDConfig) (*state.Store, func() error, error) {
		return store, func() error { return nil }, nil
	}, Ensure: ensure}
	done := make(chan error, 1)
	go func() { done <- service.runEndpoint(ctx, store.Dir(), vmdconfig.Default(), d) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	client, err := lifecycleclient.Open(ctx, lifecyclewire.Configuration{Socket: lifecyclewire.Socket(store.Dir(), d.ID), Port: "host", Generation: "generation"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := client.Close(); err != nil {
			t.Error(err)
		}
	})
	return client
}

func TestNativeSessionScopedPowerReplayAndRevocation(t *testing.T) {
	store, d := nativeStore(t)
	var starts atomic.Int32
	client := connectNative(t, store, d, func(ctx context.Context, _ *state.Store, target string, authorize func(context.Context) error, _ vmdconfig.VMDConfig) error {
		if target != "chip" {
			t.Errorf("wrong target=%s", target)
		}
		if err := authorize(ctx); err != nil {
			return err
		}
		starts.Add(1)
		return nil
	})
	if _, err := client.Power("host"); err == nil {
		t.Fatal("source unexpectedly has power authority")
	}
	chip, err := client.Power("chip")
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		op, err := chip.EnsureOn(t.Context(), "same-request")
		if err != nil {
			t.Fatal(err)
		}
		if err := op.Wait(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if starts.Load() != 1 {
		t.Fatalf("starts=%d", starts.Load())
	}
	if err := store.SetStackDeviceLifecycle(t.Context(), d.Stack, false); err != nil {
		t.Fatal(err)
	}
	if _, err := chip.EnsureOn(t.Context(), "revoked"); err == nil || !strings.Contains(err.Error(), "authority is unavailable") {
		t.Fatalf("revocation=%v", err)
	}
}

func TestAttachmentExitCancelsQueuedPower(t *testing.T) {
	store, d := nativeStore(t)
	var starts atomic.Int32
	client := connectNative(t, store, d, func(ctx context.Context, _ *state.Store, _ string, authorize func(context.Context) error, _ vmdconfig.VMDConfig) error {
		if err := authorize(ctx); err != nil {
			return err
		}
		starts.Add(1)
		return nil
	})
	release, err := store.ClaimStackOperation(t.Context(), d.Stack)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := release(); err != nil {
			t.Error(err)
		}
	}()
	chip, err := client.Power("chip")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := chip.EnsureOn(t.Context(), "queued"); err != nil {
		t.Fatal(err)
	}
	// Models QEMU exiting while its device has an accepted request waiting on a claim.
	if err := client.Close(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		_, err := store.DevicePowerResult(ctx, d.ID, "chip-binding", "queued")
		if err != nil {
			if !strings.HasPrefix(err.Error(), "device power operation failed\n") {
				t.Fatalf("completion=%v", err)
			}
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("attachment exit did not cancel queued request")
		case <-ticker.C:
		}
	}
	if starts.Load() != 0 {
		t.Fatal("power request escaped attachment lifetime")
	}
}

func TestQueuedPowerRejectsReplacedSourceAtMutation(t *testing.T) {
	store, d := nativeStore(t)
	var chip domain.DevicePort
	for _, p := range d.Ports {
		if p.Name == "chip" {
			chip = p
		}
	}
	if _, err := store.AcceptDevicePower(t.Context(), d.ID, chip.BindingID, "queued"); err != nil {
		t.Fatal(err)
	}
	service := &Service{Ensure: func(ctx context.Context, _ *state.Store, _ string, authorize func(context.Context) error, _ vmdconfig.VMDConfig) error {
		return authorize(ctx)
	}}
	// An old native generation cannot act on behalf of its replacement.
	source := attachment{machine: "host", port: "host", binding: "host-binding", generation: "old-generation"}
	err := service.ensureOn(t.Context(), store, vmdconfig.Default(), d, chip, "queued", source)
	want := "native device attachment is no longer running"
	if err == nil || err.Error() != want {
		t.Fatalf("mutation error=%v", err)
	}
	if _, err := store.DevicePowerResult(t.Context(), d.ID, chip.BindingID, "queued"); err == nil {
		t.Fatal("failed request has no terminal result")
	}
}

func TestPowerFailureIsDeliveredToNativeAttachment(t *testing.T) {
	store, d := nativeStore(t)
	client := connectNative(t, store, d, func(context.Context, *state.Store, string, func(context.Context) error, vmdconfig.VMDConfig) error {
		return errors.New("chip start failed")
	})
	chip, err := client.Power("chip")
	if err != nil {
		t.Fatal(err)
	}
	op, err := chip.EnsureOn(t.Context(), "failed")
	if err != nil {
		t.Fatal(err)
	}
	if err := op.Wait(t.Context()); err == nil || !strings.Contains(err.Error(), "chip start failed") {
		t.Fatalf("failure=%v", err)
	}
}

func TestAttachmentDisconnectStopsSession(t *testing.T) {
	store, d := nativeStore(t)
	server, client := net.Pipe()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	service := &Service{}
	done := make(chan error, 1)
	go func() { done <- service.serve(ctx, store, vmdconfig.Default(), d, server) }()
	wire := lifecyclewire.New(client, client)
	if err := wire.Send(lifecyclewire.Message{Method: "attach", Port: "host", Generation: "generation"}); err != nil {
		t.Fatal(err)
	}
	if _, err := wire.Receive(); err != nil {
		t.Fatal(err)
	}
	if err := client.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("session survived native attachment disconnect")
	}
}

func TestNativeAttachWaitsForRuntimeCommit(t *testing.T) {
	store, d := nativeStore(t)
	if _, err := store.Update(t.Context(), "host", func(m *domain.Machine) error {
		m.State = domain.MachineStopped
		m.Runtime.Phase = domain.RuntimeLaunching
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	server, client := net.Pipe()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	service := &Service{}
	done := make(chan error, 1)
	go func() { done <- service.serve(ctx, store, vmdconfig.Default(), d, server) }()
	t.Cleanup(func() {
		if err := client.Close(); err != nil {
			t.Error(err)
		}
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	wire := lifecyclewire.New(client, client)
	if err := wire.Send(lifecyclewire.Message{Method: "attach", Port: "host", Generation: "generation"}); err != nil {
		t.Fatal(err)
	}
	hello := make(chan lifecyclewire.Message, 1)
	received := make(chan error, 1)
	go func() { response, err := wire.Receive(); hello <- response; received <- err }()
	select {
	case err := <-received:
		t.Fatalf("native attach responded before runtime commit: %v %+v", err, <-hello)
	case <-time.After(100 * time.Millisecond):
	}
	if _, err := store.Update(t.Context(), "host", func(m *domain.Machine) error {
		m.State = domain.MachineRunning
		m.Runtime.Phase = domain.RuntimeRunning
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-received:
		if err != nil {
			t.Fatal(err)
		}
		response := <-hello
		if response.Activation == "" || response.Failure != nil {
			t.Fatalf("attachment rejected: %+v", response)
		}
	case <-ctx.Done():
		t.Fatal("native attach never observed runtime commit")
	}
}

func TestConcurrentNativeSessionsReplayOnePowerRequest(t *testing.T) {
	store, d := nativeStore(t)
	var starts atomic.Int32
	entered, release := make(chan struct{}), make(chan struct{})
	first := connectNative(t, store, d, func(ctx context.Context, _ *state.Store, _ string, authorize func(context.Context) error, _ vmdconfig.VMDConfig) error {
		if err := authorize(ctx); err != nil {
			return err
		}
		if starts.Add(1) == 1 {
			close(entered)
			select {
			case <-release:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		return nil
	})
	second, err := lifecycleclient.Open(t.Context(), lifecyclewire.Configuration{Socket: lifecyclewire.Socket(store.Dir(), d.ID), Port: "host", Generation: "generation"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := second.Close(); err != nil {
			t.Error(err)
		}
	}()
	chip, err := first.Power("chip")
	if err != nil {
		t.Fatal(err)
	}
	firstOp, err := chip.EnsureOn(t.Context(), "shared-request")
	if err != nil {
		t.Fatal(err)
	}
	<-entered
	chip2, err := second.Power("chip")
	if err != nil {
		t.Fatal(err)
	}
	secondOp, err := chip2.EnsureOn(t.Context(), "shared-request")
	if err != nil {
		t.Fatal(err)
	}
	// Leave the first operation in progress while the second session queues.
	// Both requests are already accepted; completion must be checked under the claim.
	timer := time.NewTimer(100 * time.Millisecond)
	<-timer.C
	close(release)
	if err := firstOp.Wait(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := secondOp.Wait(t.Context()); err != nil {
		t.Fatal(err)
	}
	if starts.Load() != 1 {
		t.Fatalf("one idempotency key caused %d mutations", starts.Load())
	}
}

func TestDuplicateSessionExitDoesNotCancelOriginalRequest(t *testing.T) {
	store, d := nativeStore(t)
	entered, release := make(chan struct{}), make(chan struct{})
	first := connectNative(t, store, d, func(ctx context.Context, _ *state.Store, _ string, authorize func(context.Context) error, _ vmdconfig.VMDConfig) error {
		if err := authorize(ctx); err != nil {
			return err
		}
		close(entered)
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	second, err := lifecycleclient.Open(t.Context(), lifecyclewire.Configuration{Socket: lifecyclewire.Socket(store.Dir(), d.ID), Port: "host", Generation: "generation"})
	if err != nil {
		t.Fatal(err)
	}
	chip, err := first.Power("chip")
	if err != nil {
		t.Fatal(err)
	}
	op, err := chip.EnsureOn(t.Context(), "shared-request")
	if err != nil {
		t.Fatal(err)
	}
	<-entered
	duplicate, err := second.Power("chip")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := duplicate.EnsureOn(t.Context(), "shared-request"); err != nil {
		t.Fatal(err)
	}
	if err := second.Close(); err != nil {
		t.Fatal(err)
	}
	timer := time.NewTimer(100 * time.Millisecond)
	<-timer.C
	close(release)
	if err := op.Wait(t.Context()); err != nil {
		t.Fatal(err)
	}
	complete, err := store.DevicePowerResult(t.Context(), d.ID, "chip-binding", "shared-request")
	if err != nil || !complete {
		t.Fatalf("duplicate caller poisoned original outcome: complete=%v error=%v", complete, err)
	}
}
