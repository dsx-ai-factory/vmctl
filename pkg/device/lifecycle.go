// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package device

import "context"

// AttachmentID identifies an immutable machine attachment to a logical device.
// It is not a machine name or permission to look up another machine.
type AttachmentID string

// MachinePowerState describes the attached virtual machine, independently of
// guest readiness, PCI function reset, peer connectivity, or physical supply.
type MachinePowerState string

const (
	MachinePowerUnknown MachinePowerState = "unknown"
	MachinePowerOff     MachinePowerState = "off"
	MachinePowerOn      MachinePowerState = "on"
	MachinePowerPaused  MachinePowerState = "paused"
)

type LifecycleKind string

const (
	LifecycleSnapshot LifecycleKind = "snapshot"
	LifecycleStarted  LifecycleKind = "started"
	LifecycleReset    LifecycleKind = "reset"
	LifecycleStopped  LifecycleKind = "stopped"
	LifecyclePaused   LifecycleKind = "paused"
	LifecycleResumed  LifecycleKind = "resumed"
)

// LifecycleEvent reports observed machine behavior, never mere acceptance of
// a management request. Reset means a system reset observed by the hypervisor;
// it does not imply supply removal, PCIe PERST#, or guest readiness. Kexec, a
// guest boot-ID change, PCI function reset, and peer reconnection do not by
// themselves produce Started or Reset.
//
// Revision is nonzero, increases for each new event, and is stable on replay.
// Its scope is the immutable attachment; it must survive machine runtime
// replacement and transport reconnection. A snapshot has the revision of the
// state it describes. Providers must distinguish lost history from no change.
type LifecycleEvent struct {
	Revision uint64
	Kind     LifecycleKind
	Power    MachinePowerState
}

// MachineObserver is an explicitly granted observation capability. Holding it
// does not grant power control. The framework binds it to one attachment and
// revokes it when that attachment, device, or owning stack is removed.
type MachineObserver interface {
	ID() AttachmentID
	// Observe atomically establishes observation and captures its initial
	// snapshot, so a transition cannot be lost between reading and watching.
	Observe(context.Context) (LifecycleStream, error)
}

// LifecycleStream begins with a Snapshot, then returns ordered observations.
// Duplicate delivery is permitted. Reconnection resumes the same observation;
// a repeated snapshot is not a new startup reconciliation. If history cannot
// be resumed, Next returns an error instead of silently dropping transitions.
// Providers report structured diagnostics and retain the original cause.
//
// Next may block and is for controller workers, never QEMU callbacks. Context
// cancellation, revocation, or Close must unblock it. The caller serializes
// Next calls; Close is idempotent and may run concurrently with Next.
type LifecycleStream interface {
	Next(context.Context) (LifecycleEvent, error)
	Close() error
}

// PowerControl is a separately granted capability for one attached machine.
// It cannot stop, restart, select, or create a machine. Implementations must
// revalidate attachment authority at the lifecycle mutation boundary and
// serialize with existing machine operations, including deletion and teardown.
type PowerControl interface {
	// EnsureOn accepts an asynchronous operation. A running machine is left
	// running; a paused machine remains paused. It uses the machine's
	// existing configuration and does not wait for guest readiness.
	//
	// requestID is a nonempty opaque idempotency key scoped to this controller
	// and target attachment. Reusing it returns the original operation and
	// must not start a machine again after a later deliberate shutdown.
	// Conflicting operations return an error rather than silently overriding
	// shutdown. Revocation cancels pending work and prevents further starts.
	EnsureOn(ctx context.Context, requestID string) (PowerOperation, error)
}

// PowerOperation distinguishes acceptance from successful completion. Wait
// returns nil only once the machine is powered on (running or paused), or a
// structured diagnostic on failure. Calls may be repeated and must respect
// context cancellation.
// Canceling a wait does not undo an already completed power operation; its
// owning runtime is responsible for canceling pending work during teardown.
type PowerOperation interface {
	Wait(context.Context) error
}

// LifecycleServices exposes only this device's local attachment capabilities.
// A session cannot address arbitrary machines or issue general daemon commands.
type LifecycleServices interface {
	ActivationID() string
	Observer(port string) (MachineObserver, error)
	Power(port string) (PowerControl, error)
	Close() error
}
