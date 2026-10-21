// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"io"
	"time"

	"github.com/nvidia-dev/vmctl/internal/backend"
	"github.com/nvidia-dev/vmctl/internal/clients/qemuimg"
	"github.com/nvidia-dev/vmctl/internal/device"
	"github.com/nvidia-dev/vmctl/internal/devicepackage"
	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/internal/firmwarepackage"
	vmimage "github.com/nvidia-dev/vmctl/internal/image"
	"github.com/nvidia-dev/vmctl/internal/lifecycle"
	"github.com/nvidia-dev/vmctl/internal/network"
	"github.com/nvidia-dev/vmctl/internal/pairing"
	"github.com/nvidia-dev/vmctl/internal/state"
	"github.com/nvidia-dev/vmctl/internal/vmdconfig"
)

// Scope contains the resolved configuration shared by services in one
// application invocation. Context cancellation and deadlines remain in the
// context.Context passed to each operation.
type Scope struct {
	StateDir      string
	WorkingDir    string
	Environment   []string
	ProcessOnly   bool
	DaemonRequest bool
	VMDConfig     vmdconfig.VMDConfig
	Stdin         io.Reader
	Stdout        io.Writer
	Stderr        io.Writer
	Emit          EmitEvent
}

type EventKind string

const (
	EventMachineWaiting            EventKind = "machine-waiting"
	EventMachineHealthWaiting      EventKind = "machine-health-waiting"
	EventWarning                   EventKind = "warning"
	EventDeviceQEMUVersionMismatch EventKind = "device-qemu-version-mismatch"
	EventImageExporting            EventKind = "image-exporting"
	EventImagePushing              EventKind = "image-pushing"
	EventImagePulling              EventKind = "image-pulling"
	EventNetworkExportDrift        EventKind = "network-export-drift"
)

type Event struct {
	Kind      EventKind
	Machine   string
	Err       error
	Target    string
	Reference string
	Network   string
	State     string
}

type EmitEvent func(context.Context, Event) error

// RuntimeFactory opens one scoped application runtime.
type RuntimeFactory func(context.Context, Scope) (Runtime, error)

// Runtime groups the typed application capabilities composed for one scope.
type Runtime struct {
	machinePower     lifecycle.PowerControl
	bootDeviceMedia  func(context.Context, string, func(context.Context) error, domain.DeviceBootMedia, io.Reader) (domain.Machine, error)
	useDeviceMachine func(context.Context, string, func(context.Context) error, string, func(context.Context, domain.Machine) error) (domain.Machine, error)
	deviceConsole    ConnectResolvedMachineConsole
	ensureDeviceOn   func(context.Context, string, func(context.Context) error) (domain.Machine, error)
	StateDir         string
	VMDConfig        vmdconfig.VMDConfig
	Machines         MachineService
	Images           ImageService
	System           SystemService
	Networks         NetworkService
	Devices          *device.Service
	DevicePackages   *devicepackage.Service
	FirmwarePackages *firmwarepackage.Service
	Volumes          VolumeService
	Pairing          PairingService
	Stacks           StackService
	Host             HostService
	Daemon           DaemonService
	Completion       CompletionService
	Vsock            VsockService
	Close            func() error
}

type NetworkRuntime struct {
	Attachments network.Manager
	Exports     network.ExportManager
	Links       network.LinkManager
	Pairs       pairing.Runtime
}

type NetworkRuntimeFactory func(*state.Store) NetworkRuntime

// ReconcileRuntime performs one runtime observation and durable-state
// reconciliation pass.
type ReconcileRuntime func(context.Context) error

// RequestRuntimeReconcile asks the daemon to reconcile one state directory in
// the background. Requests are hints and must not block the calling command.
type RequestRuntimeReconcile func(string, vmdconfig.VMDConfig)

// RecoveryFactory optionally decorates the shared machine lifecycle recovery capability.
// Both exact-machine and directory recovery use the same capability.
type RecoveryFactory func(lifecycle.Recovery) lifecycle.Recovery

// WaitMachineReady waits using the first context and persists its observation
// using the second, invocation-scoped context. Keeping those lifetimes
// separate allows a timed-out probe result to be recorded before returning.
type WaitMachineReady func(context.Context, context.Context, domain.Machine) error

type ReadinessFactory func(*state.Store, EmitEvent) WaitMachineReady

type ObserveMachineHealth func(context.Context, context.Context, domain.Machine, bool) (domain.ProbeObservation, error)

type HealthFactory func(*state.Store, EmitEvent) ObserveMachineHealth

type ShellFactory func(*state.Store) PrepareResolvedMachineShell
type CopyFactory func(*state.Store, Scope) CopyResolvedMachineFiles

type ImageBuilderFactory func(Scope) vmimage.Builder

type DiscoverPairEndpoints func(int) ([]pairing.EndpointCandidate, error)

type HostServiceFactory func(Scope) HostService
type DaemonServiceFactory func(Scope) DaemonService

// RuntimeDependencies contains process-level dependencies shared by the
// scoped services constructed by NewRuntimeFactory.
type RuntimeDependencies struct {
	OpenStore          state.StoreOpener
	Backend            backend.VM
	QEMUVersion        device.QEMUVersionReader
	Console            backend.ConsoleOpener
	InteractiveConsole backend.ConsoleConnector
	Disk               lifecycle.MachineDisk
	ObserveDisk        ObserveMachineDisk
	Network            NetworkRuntimeFactory
	Recovery           RecoveryFactory
	RequestReconcile   RequestRuntimeReconcile
	Readiness          ReadinessFactory
	Health             HealthFactory
	Shell              ShellFactory
	Copy               CopyFactory
	ImageBuilder       vmimage.Builder
	// ImageDisks overrides image inspection and transformation; nil uses the live client.
	ImageDisks        qemuimg.Client
	PairEndpoints     DiscoverPairEndpoints
	PairEndpointCheck pairing.EndpointAvailabilityChecker
	Host              HostServiceFactory
	Daemon            DaemonServiceFactory
	DialVsock         DialVsock
	HostArchitecture  string
	// ImageBuilderFactory binds build output to one request. When configured,
	// it takes precedence over the shared ImageBuilder dependency.
	ImageBuilderFactory ImageBuilderFactory
	// AllowReadinessWithoutProbe records that the injected readiness adapter
	// can wait without a declarative guest probe.
	AllowReadinessWithoutProbe bool
	NewID                      func() (string, error)
	Now                        func() time.Time
}
