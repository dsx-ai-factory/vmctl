// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

// Package equipmentbridge exposes a single vmctl machine to InfraSim's
// EquipmentBridge over the power registers of its YADL harness protocol.
package equipmentbridge

import (
	"context"
	"io"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/NVIDIA/vmctl/internal/diagnostic"
	"github.com/NVIDIA/vmctl/internal/domain"
	"github.com/NVIDIA/vmctl/internal/logging"
)

// Power operates on a machine ID selected by vmctl, never by a wire request.
type Power interface {
	Inspect(ctx context.Context, target string) (domain.Machine, error)
	Apply(ctx context.Context, id, action string) error
}

var deviceName = regexp.MustCompile("^[a-zA-Z0-9_-]{1,128}$")

// Serve pins a name or ID once for the lifetime of this foreground command.
func Serve(ctx context.Context, socket, device, target string, power Power) error {
	return ServeWithEvents(ctx, socket, device, target, power, nil)
}

// ServeWithEvents records verified power changes and status reads to events.
func ServeWithEvents(ctx context.Context, socket, device, target string, power Power, events io.Writer) error {
	if !deviceName.MatchString(device) {
		return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "EquipmentBridge device name must contain 1 to 128 letters, digits, underscores or hyphens"}
	}
	m, err := power.Inspect(ctx, target)
	if err != nil {
		return err
	}
	if m.ID == "" || target == "" || (!strings.EqualFold(m.ID, target) && m.Name != target) {
		return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "EquipmentBridge requires an exact machine name or full ID"}
	}
	b := &bridge{events: events, machine: m.ID, device: device, power: power, replies: make(map[key]receipt)}
	return serve(ctx, socket, b.handle)
}

type key struct {
	source string
	id     uint64
}

type receipt struct {
	request  request
	response response
}

type bridge struct {
	events          io.Writer
	machine, device string
	power           Power
	mu              sync.Mutex
	replies         map[key]receipt
	nextRequest     time.Time
}

// Bound receipt growth over the command deadline without evicting replies
// or locking out power commands after a long run of status polls. Allow
// bursts for handshakes and more than the client's usual ten polls/sec.
const (
	requestInterval = time.Second / 16
	requestBurst    = 32
)

// Called under mu, after replay lookup. Only new requests consume a slot.
func (b *bridge) pace(ctx context.Context) error {
	now := time.Now()
	earliest := now.Add(-(requestBurst - 1) * requestInterval)
	if b.nextRequest.Before(earliest) {
		b.nextRequest = earliest
	}
	if wait := b.nextRequest.Sub(now); wait > 0 {
		timer := time.NewTimer(wait)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
		}
	}
	b.nextRequest = b.nextRequest.Add(requestInterval)
	return nil
}

func (b *bridge) handle(ctx context.Context, frame []byte) response {
	r, err := decode(frame, b.device)
	if err != nil {
		return b.reject(ctx, r.ID, err)
	}
	if len(r.Source) > 256 {
		return b.reject(ctx, r.ID, protocolError("invalid_value", "source exceeds 256 bytes", nil))
	}
	// A retry racing the original request must wait for its result. Power
	// and status operations are ordered together, including across connections.
	b.mu.Lock()
	defer b.mu.Unlock()
	k := key{r.Source, r.ID}
	if old, found := b.replies[k]; found {
		if old.request != r {
			return b.reject(ctx, r.ID, protocolError("invalid_value", "request ID reused for a different operation", nil))
		}
		return old.response
	}
	if err := b.pace(ctx); err != nil {
		return b.reject(ctx, r.ID, err)
	}
	reply, err := b.execute(ctx, r)
	if err != nil {
		reply = b.reject(ctx, r.ID, err)
	}
	b.replies[k] = receipt{r, reply}
	return reply
}

func (b *bridge) reject(ctx context.Context, id uint64, err error) response {
	logging.Warn(ctx, "EquipmentBridge request rejected", "machine", b.machine, "request_id", id, "error", err)
	return failure(id, err)
}

const (
	powerOn  uint64 = 0
	powerOff uint64 = 1 << 5
)

func (b *bridge) observe(ctx context.Context) (domain.Machine, uint64, error) {
	m, err := b.power.Inspect(ctx, b.machine)
	if err != nil {
		return m, 0, err
	}
	if m.ID != b.machine {
		return m, 0, protocolError("unavailable", "bound machine no longer exists", nil)
	}
	if m.BootIntent == nil {
		switch m.State {
		case domain.MachineStopped:
			if m.Runtime == nil {
				return m, powerOff, nil
			}
		case domain.MachineRunning, domain.MachineFrozen:
			if m.Runtime != nil && m.Runtime.Phase == domain.RuntimeRunning {
				return m, powerOn, nil
			}
		}
	}
	return m, 0, protocolError("busy", "machine power state is unsettled", nil)
}

func (b *bridge) execute(ctx context.Context, r request) (response, error) {
	if r.Op == "session" {
		reply := success(r.ID)
		reply.stop = true
		return reply, nil
	}
	if err := ctx.Err(); err != nil {
		return response{}, err
	}
	// InfraSim identifies the card when it connects, even mid-boot.
	// Only status reads and power actions depend on the VM's runtime.
	if r.readsID() {
		return reading(r.ID, cardID), nil
	}
	before, state, err := b.observe(ctx)
	if err != nil {
		return response{}, err
	}
	if r.Op == "get" {
		if err := b.record(r, "readback", before.Name, nil, snapshot(before, state)); err != nil {
			logging.Warn(ctx, "EquipmentBridge readback event lost", "machine", b.machine, "request_id", r.ID, "error", err)
		}
		return reading(r.ID, state), nil
	}

	action := r.powerAction()
	restart := action == "PowerCycle" || action == "ForceRestart"
	if restart && state == powerOff {
		return response{}, protocolError("busy", "cannot restart a powered-off machine", nil)
	}
	want := powerOn
	if action == "ForceOff" || action == "GracefulShutdown" {
		want = powerOff
	}
	if !restart && state == want {
		return success(r.ID), nil
	}
	original := snapshot(before, state)
	if err := b.record(r, "request", before.Name, original, nil); err != nil {
		return response{}, err
	}
	if err := b.power.Apply(ctx, b.machine, action); err != nil {
		return response{}, err
	}
	after, observed, err := b.observe(ctx)
	if err != nil {
		return response{}, err
	}
	if observed != want || (restart && !newBoot(before.Runtime, after.Runtime)) {
		return response{}, protocolError("unavailable", "machine power change could not be verified", nil)
	}
	// A failed event write cannot undo a verified action. Reporting failure
	// here could cause a caller to request a second restart.
	if err := b.record(r, "transition", after.Name, original, snapshot(after, observed)); err != nil {
		logging.Warn(ctx, "EquipmentBridge transition event lost", "machine", b.machine, "request_id", r.ID, "error", err)
	}
	return success(r.ID), nil
}

func newBoot(before, after *domain.Runtime) bool {
	if before.BootID != "" && after.BootID != "" {
		return before.BootID != after.BootID
	}
	return before.Generation != "" && after.Generation != "" && before.Generation != after.Generation
}
