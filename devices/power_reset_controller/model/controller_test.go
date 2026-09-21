// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/pkg/device"
)

var endOfLifecycle = errors.New("end of test lifecycle")

type step struct {
	event  device.LifecycleEvent
	before func()
	err    error
}

type testStream struct {
	steps    []step
	closed   int
	closeErr error
}

func (s *testStream) Next(ctx context.Context) (device.LifecycleEvent, error) {
	if err := ctx.Err(); err != nil {
		return device.LifecycleEvent{}, err
	}
	if len(s.steps) == 0 {
		return device.LifecycleEvent{}, endOfLifecycle
	}
	next := s.steps[0]
	s.steps = s.steps[1:]
	if next.before != nil {
		next.before()
	}
	return next.event, next.err
}

func (s *testStream) Close() error {
	s.closed++
	return s.closeErr
}

type testObserver struct {
	id       device.AttachmentID
	stream   device.LifecycleStream
	err      error
	observed int
}

func (o *testObserver) ID() device.AttachmentID { return o.id }
func (o *testObserver) Observe(context.Context) (device.LifecycleStream, error) {
	o.observed++
	return o.stream, o.err
}

type testOperation struct {
	err   error
	waits int
	block bool
}

func (o *testOperation) Wait(ctx context.Context) error {
	o.waits++
	if o.block {
		<-ctx.Done()
		return ctx.Err()
	}
	return o.err
}

type testPower struct {
	on        bool
	starts    int
	requests  []string
	err       error
	operation *testOperation
	noResult  bool
}

func (p *testPower) EnsureOn(ctx context.Context, requestID string) (device.PowerOperation, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	p.requests = append(p.requests, requestID)
	if p.err != nil {
		return nil, p.err
	}
	if p.noResult {
		return nil, nil
	}
	if !p.on {
		p.starts++
		p.on = true
	}
	return p.operation, nil
}

func observation(revision uint64, kind device.LifecycleKind, power device.MachinePowerState) step {
	return step{event: device.LifecycleEvent{Revision: revision, Kind: kind, Power: power}}
}

func TestDirectedPowerPolicy(t *testing.T) {
	tests := []struct {
		name     string
		chipOn   bool
		steps    func(*testPower) []step
		requests []string
		starts   int
	}{
		{
			name: "host start powers on stopped chip",
			steps: func(*testPower) []step {
				return []step{observation(1, device.LifecycleSnapshot, device.MachinePowerOff), observation(2, device.LifecycleStarted, device.MachinePowerOn)}
			},
			requests: []string{"event/host-binding/2"}, starts: 1,
		},
		{
			name: "initial running host reconciles stopped chip",
			steps: func(*testPower) []step {
				return []step{observation(7, device.LifecycleSnapshot, device.MachinePowerOn)}
			},
			requests: []string{"reconcile/activation-1"}, starts: 1,
		},
		{
			name: "initial paused host is powered on",
			steps: func(*testPower) []step {
				return []step{observation(7, device.LifecycleSnapshot, device.MachinePowerPaused)}
			},
			requests: []string{"reconcile/activation-1"}, starts: 1,
		},
		{
			name: "system resets leave running chip running", chipOn: true,
			steps: func(*testPower) []step {
				return []step{observation(1, device.LifecycleSnapshot, device.MachinePowerOn), observation(2, device.LifecycleReset, device.MachinePowerOn), observation(3, device.LifecycleReset, device.MachinePowerOn)}
			},
			requests: []string{"reconcile/activation-1", "event/host-binding/2", "event/host-binding/3"},
		},
		{
			name: "system reset wakes chip after its deliberate shutdown",
			steps: func(chip *testPower) []step {
				reset := observation(2, device.LifecycleReset, device.MachinePowerOn)
				reset.before = func() { chip.on = false }
				return []step{observation(1, device.LifecycleSnapshot, device.MachinePowerOn), reset}
			},
			requests: []string{"reconcile/activation-1", "event/host-binding/2"}, starts: 2,
		},
		{
			name: "replayed events do not undo a later chip shutdown",
			steps: func(chip *testPower) []step {
				duplicate := observation(2, device.LifecycleReset, device.MachinePowerOn)
				duplicate.before = func() { chip.on = false }
				return []step{observation(1, device.LifecycleSnapshot, device.MachinePowerOff), observation(2, device.LifecycleReset, device.MachinePowerOn), duplicate, observation(1, device.LifecycleSnapshot, device.MachinePowerOff)}
			},
			requests: []string{"event/host-binding/2"}, starts: 1,
		},
		{
			name: "snapshots and pause resume are not resets",
			steps: func(chip *testPower) []step {
				reconnect := observation(1, device.LifecycleSnapshot, device.MachinePowerOn)
				reconnect.before = func() { chip.on = false }
				return []step{
					observation(1, device.LifecycleSnapshot, device.MachinePowerOn), reconnect,
					observation(2, device.LifecycleSnapshot, device.MachinePowerOn),
					observation(3, device.LifecyclePaused, device.MachinePowerPaused),
					observation(4, device.LifecycleResumed, device.MachinePowerOn),
				}
			},
			requests: []string{"reconcile/activation-1"}, starts: 1,
		},
		{
			name: "host stopping does not control chip",
			steps: func(*testPower) []step {
				return []step{observation(1, device.LifecycleSnapshot, device.MachinePowerUnknown), observation(2, device.LifecycleStopped, device.MachinePowerOff)}
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			op := &testOperation{}
			chip := &testPower{on: test.chipOn, operation: op}
			stream := &testStream{steps: test.steps(chip)}
			host := &testObserver{id: "host-binding", stream: stream}
			err := (Controller{Host: host, Chip: chip}).Run(t.Context(), "activation-1")
			if !errors.Is(err, endOfLifecycle) {
				t.Fatalf("Run error = %v", err)
			}
			if !slices.Equal(chip.requests, test.requests) || chip.starts != test.starts {
				t.Fatalf("requests = %v, starts = %d; want %v, %d", chip.requests, chip.starts, test.requests, test.starts)
			}
			if op.waits != len(test.requests) || stream.closed != 1 {
				t.Fatalf("operation waits = %d, stream closes = %d", op.waits, stream.closed)
			}
		})
	}
}

func TestNewActivationReconcilesIndependentlyOfReconnection(t *testing.T) {
	chip := &testPower{operation: &testOperation{}}
	for _, activation := range []string{"first", "second"} {
		chip.on = false
		host := &testObserver{id: "host-binding", stream: &testStream{steps: []step{observation(4, device.LifecycleSnapshot, device.MachinePowerOn)}}}
		if err := (Controller{Host: host, Chip: chip}).Run(t.Context(), activation); !errors.Is(err, endOfLifecycle) {
			t.Fatal(err)
		}
	}
	if !slices.Equal(chip.requests, []string{"reconcile/first", "reconcile/second"}) || chip.starts != 2 {
		t.Fatalf("requests = %v, starts = %d", chip.requests, chip.starts)
	}
}

func TestControllerFailureDiagnostics(t *testing.T) {
	cause := errors.New("provider failure")
	permission := &diagnostic.Error{Code: diagnostic.CodePermission, Summary: "attachment authority was revoked", Cause: cause}
	tests := []struct {
		name   string
		change func(*testObserver, *testStream, *testPower)
		want   string
		cause  error
		code   diagnostic.Code
	}{
		{"observation denied", func(h *testObserver, _ *testStream, _ *testPower) { h.err = permission }, "power controller cannot observe its host\n  system error:\n    attachment authority was revoked\n      system error: provider failure", cause, diagnostic.CodePermission},
		{"stream revoked", func(_ *testObserver, s *testStream, _ *testPower) { s.steps = []step{{err: permission}} }, "power controller host observation ended\n  system error:\n    attachment authority was revoked\n      system error: provider failure", cause, diagnostic.CodePermission},
		{"request denied", func(_ *testObserver, _ *testStream, p *testPower) { p.err = permission }, "power controller cannot request chip power-on\n  system error:\n    attachment authority was revoked\n      system error: provider failure", cause, diagnostic.CodePermission},
		{"completion failure", func(_ *testObserver, _ *testStream, p *testPower) { p.operation.err = cause }, "power controller chip power-on did not complete\n  system error: provider failure", cause, diagnostic.CodeUnavailable},
		{"missing stream", func(h *testObserver, _ *testStream, _ *testPower) { h.stream = nil }, "power controller received no host lifecycle stream", nil, diagnostic.CodeInternal},
		{"missing operation", func(_ *testObserver, _ *testStream, p *testPower) { p.noResult = true }, "power controller received no chip power operation", nil, diagnostic.CodeInternal},
		{"missing attachment identity", func(h *testObserver, _ *testStream, _ *testPower) { h.id = "" }, "power controller host attachment has no identity", nil, diagnostic.CodeInvalidInput},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			stream := &testStream{steps: []step{observation(1, device.LifecycleSnapshot, device.MachinePowerOn)}}
			host := &testObserver{id: "host-binding", stream: stream}
			chip := &testPower{operation: &testOperation{}}
			test.change(host, stream, chip)
			err := (Controller{Host: host, Chip: chip}).Run(t.Context(), "activation")
			if err == nil || err.Error() != test.want || !diagnostic.IsCode(err, test.code) {
				t.Fatalf("error = %v, want %s (%s)", err, test.want, test.code)
			}
			if test.cause != nil && !errors.Is(err, test.cause) {
				t.Fatalf("original cause missing: %v", err)
			}
		})
	}
}

func TestControllerRejectsInvalidObservation(t *testing.T) {
	tests := []struct {
		event device.LifecycleEvent
		want  string
	}{
		{device.LifecycleEvent{}, "power controller received a lifecycle event without a revision"},
		{device.LifecycleEvent{Revision: 1, Kind: device.LifecycleSnapshot, Power: "bad"}, "power controller received an unknown machine power state"},
		{device.LifecycleEvent{Revision: 1, Kind: "bad", Power: device.MachinePowerOn}, "power controller received an unknown lifecycle event"},
		{device.LifecycleEvent{Revision: 1, Kind: device.LifecycleReset, Power: device.MachinePowerOff}, "power controller received inconsistent lifecycle state"},
		{device.LifecycleEvent{Revision: 1, Kind: device.LifecycleReset, Power: device.MachinePowerOn}, "power controller host observation must begin with a snapshot"},
	}
	for _, test := range tests {
		t.Run(test.want, func(t *testing.T) {
			stream := &testStream{steps: []step{{event: test.event}}}
			host := &testObserver{id: "host-binding", stream: stream}
			chip := &testPower{operation: &testOperation{}}
			err := (Controller{Host: host, Chip: chip}).Run(t.Context(), "activation")
			if err == nil || err.Error() != test.want || len(chip.requests) != 0 || stream.closed != 1 {
				t.Fatalf("error = %v, requests = %v, closes = %d", err, chip.requests, stream.closed)
			}
		})
	}
}

func TestControllerRequiresCapabilitiesAndActivation(t *testing.T) {
	host := &testObserver{id: "host-binding"}
	chip := &testPower{}
	for _, test := range []struct {
		controller Controller
		activation string
	}{
		{Controller{Host: host, Chip: chip}, ""},
		{Controller{Chip: chip}, "activation"},
		{Controller{Host: host}, "activation"},
	} {
		err := test.controller.Run(t.Context(), test.activation)
		if err == nil || err.Error() != "power controller requires an activation identity, a host observer, and chip power control" {
			t.Fatalf("error = %v", err)
		}
	}
}

func TestControllerRetainsCloseFailureWithPrimaryFailure(t *testing.T) {
	closeErr := errors.New("close failed")
	stream := &testStream{closeErr: closeErr}
	host := &testObserver{id: "host-binding", stream: stream}
	err := (Controller{Host: host, Chip: &testPower{}}).Run(t.Context(), "activation")
	if !errors.Is(err, endOfLifecycle) || !errors.Is(err, closeErr) {
		t.Fatalf("primary or cleanup cause lost: %v", err)
	}
	want := "power controller host observation ended\n  system error: end of test lifecycle"
	if err.Error() != want || stream.closed != 1 {
		t.Fatalf("error = %v, stream closes = %d", err, stream.closed)
	}
	primary := diagnostic.Primary(err)
	if primary == nil {
		t.Fatalf("missing primary diagnostic: %v", err)
	}
	related := primary.Related
	if len(related) != 1 || related[0].Error() != "power controller cannot close its host observation\n  system error: close failed" {
		t.Fatalf("related errors = %v", related)
	}
}

type blockingStream struct{ closed bool }

func (*blockingStream) Next(ctx context.Context) (device.LifecycleEvent, error) {
	<-ctx.Done()
	return device.LifecycleEvent{}, ctx.Err()
}
func (s *blockingStream) Close() error { s.closed = true; return nil }

func TestControllerCancellation(t *testing.T) {
	t.Run("before observation", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		host := &testObserver{id: "host-binding"}
		err := (Controller{Host: host, Chip: &testPower{}}).Run(ctx, "activation")
		if !errors.Is(err, context.Canceled) || host.observed != 0 {
			t.Fatalf("error = %v, observations = %d", err, host.observed)
		}
	})
	t.Run("during observation", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			stream := &blockingStream{}
			host := &testObserver{id: "host-binding", stream: stream}
			chip := &testPower{}
			done := make(chan error, 1)
			go func() { done <- (Controller{Host: host, Chip: chip}).Run(ctx, "activation") }()
			synctest.Wait()
			cancel()
			if err := <-done; !errors.Is(err, context.Canceled) || !stream.closed || len(chip.requests) != 0 {
				t.Fatalf("error = %v, closed = %t, requests = %v", err, stream.closed, chip.requests)
			}
		})
	})
	t.Run("during operation completion", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			stream := &testStream{steps: []step{observation(1, device.LifecycleSnapshot, device.MachinePowerOn), observation(2, device.LifecycleReset, device.MachinePowerOn)}}
			host := &testObserver{id: "host-binding", stream: stream}
			chip := &testPower{operation: &testOperation{block: true}}
			done := make(chan error, 1)
			go func() { done <- (Controller{Host: host, Chip: chip}).Run(ctx, "activation") }()
			synctest.Wait()
			cancel()
			if err := <-done; !errors.Is(err, context.Canceled) || stream.closed != 1 || len(chip.requests) != 1 {
				t.Fatalf("error = %v, closes = %d, requests = %v", err, stream.closed, chip.requests)
			}
		})
	})
}
