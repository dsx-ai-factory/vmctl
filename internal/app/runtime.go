// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package app composes scoped application services independently from command
// syntax and presentation adapters.
package app

import (
	"context"
	"strings"
	"time"

	"github.com/awrenn/vm/internal/backend"
	"github.com/awrenn/vm/internal/diagnostic"
	"github.com/awrenn/vm/internal/domain"
	vmimage "github.com/awrenn/vm/internal/image"
	"github.com/awrenn/vm/internal/lifecycle"
	"github.com/awrenn/vm/internal/network"
	"github.com/awrenn/vm/internal/ociregistry"
	"github.com/awrenn/vm/internal/state"
)

// Scope contains the resolved configuration shared by services in one
// application invocation. Context cancellation and deadlines remain in the
// context.Context passed to each operation.
type Scope struct {
	StateDir   string
	WorkingDir string
	Emit       EmitEvent
}

type EventKind string

const (
	EventMachineWaiting       EventKind = "machine-waiting"
	EventMachineHealthWaiting EventKind = "machine-health-waiting"
	EventWarning              EventKind = "warning"
	EventImageExporting       EventKind = "image-exporting"
	EventImagePushing         EventKind = "image-pushing"
	EventImagePulling         EventKind = "image-pulling"
)

type Event struct {
	Kind      EventKind
	Machine   string
	Err       error
	Target    string
	Reference string
}

type EmitEvent func(context.Context, Event) error

// RuntimeFactory opens one scoped application runtime.
type RuntimeFactory func(context.Context, Scope) (Runtime, error)

// Runtime groups the typed application capabilities that share one state
// store. Store is exposed temporarily while legacy CLI commands migrate to
// named capabilities.
type Runtime struct {
	Store    *state.Store
	Machines MachineService
	Images   ImageService
	Close    func() error
}

// NetworkManagerFactory constructs the scoped network runtime for a store.
type NetworkManagerFactory func(*state.Store) network.Manager

// ReconcileRuntime performs one runtime observation and durable-state
// reconciliation pass.
type ReconcileRuntime func(context.Context) error

// ReconcilerFactory constructs the scoped reconciler after the network
// runtime is known.
type ReconcilerFactory func(*state.Store, network.Manager) ReconcileRuntime

// WaitMachineReady waits using the first context and persists its observation
// using the second, invocation-scoped context. Keeping those lifetimes
// separate allows a timed-out probe result to be recorded before returning.
type WaitMachineReady func(context.Context, context.Context, domain.Machine) error

type ReadinessFactory func(*state.Store, EmitEvent) WaitMachineReady

type ObserveMachineHealth func(context.Context, context.Context, domain.Machine, bool) (domain.ProbeObservation, error)

type HealthFactory func(*state.Store, EmitEvent) ObserveMachineHealth

type ShellFactory func(*state.Store) PrepareResolvedMachineShell

// RuntimeDependencies contains process-level dependencies shared by the
// scoped services constructed by NewRuntimeFactory.
type RuntimeDependencies struct {
	Backend          backend.VM
	Disk             lifecycle.MachineDisk
	Network          NetworkManagerFactory
	Reconciler       ReconcilerFactory
	Readiness        ReadinessFactory
	Health           HealthFactory
	Shell            ShellFactory
	ImageBuilder     vmimage.Builder
	HostArchitecture string
	NewID            func() (string, error)
	Now              func() time.Time
}

// NewRuntimeFactory returns a factory that opens a store and composes the
// application services for one explicit scope.
func NewRuntimeFactory(dependencies RuntimeDependencies) RuntimeFactory {
	return func(_ context.Context, scope Scope) (Runtime, error) {
		if strings.TrimSpace(scope.StateDir) == "" {
			return Runtime{}, &diagnostic.Error{
				Code: diagnostic.CodeInvalidInput, Summary: "application runtime state directory is required",
				Fields: []diagnostic.Field{{Label: "expected value", Value: "a non-empty state directory path"}},
			}
		}
		store, err := state.New(scope.StateDir)
		if err != nil {
			return Runtime{}, err
		}
		var networkManager network.Manager
		if dependencies.Network != nil {
			networkManager = dependencies.Network(store)
		}
		var reconcile ReconcileRuntime
		if dependencies.Reconciler != nil {
			reconcile = dependencies.Reconciler(store, networkManager)
		}
		var waitReady WaitMachineReady
		if dependencies.Readiness != nil {
			waitReady = dependencies.Readiness(store, scope.Emit)
		}
		var observeHealth ObserveMachineHealth
		if dependencies.Health != nil {
			observeHealth = dependencies.Health(store, scope.Emit)
		}
		resourceService := lifecycle.NewMachineService(store, dependencies.Disk, dependencies.Backend, networkManager)
		imageResourceService := vmimage.NewImageService(store, resourceService, dependencies.ImageBuilder)
		registryCredentials := ociregistry.NewCredentialService()
		registryTransfer := ociregistry.NewTransferService(store.Dir(), imageResourceService)
		var openConsole OpenResolvedMachineConsole
		if console, ok := dependencies.Backend.(backend.ConsoleOpener); ok {
			openConsole = console.OpenConsole
		}
		var prepareShell PrepareResolvedMachineShell
		if dependencies.Shell != nil {
			prepareShell = dependencies.Shell(store)
		}
		machines := NewMachineService(MachineServiceConfig{
			ResolveImage:   store.ResolveImage,
			ResolveMachine: store.Resolve,
			ResolveNetwork: func(ctx context.Context, name string) (domain.Network, error) {
				return network.Resolve(ctx, store, name)
			},
			CreateResolved:           resourceService.Create,
			ListResolved:             store.List,
			CloneResolved:            resourceService.Clone,
			StartResolved:            resourceService.Start,
			StopResolved:             resourceService.Stop,
			RestartResolved:          resourceService.Restart,
			KillResolved:             resourceService.Kill,
			FreezeResolved:           resourceService.Freeze,
			UnfreezeResolved:         resourceService.Unfreeze,
			DestroyResolved:          resourceService.Destroy,
			PublishResolved:          resourceService.Publish,
			UnpublishResolved:        resourceService.Unpublish,
			ListPublicationsResolved: resourceService.ListPublications,
			WaitReady:                waitReady,
			ObserveHealth:            observeHealth,
			OpenConsole:              openConsole,
			PrepareShell:             prepareShell,
			AttachNetworkResolved:    resourceService.AttachNetwork,
			DetachNetworkResolved:    resourceService.DetachNetwork,
			DetachRequiresRestart:    resourceService.NetworkDetachRequiresRestart,
			Emit:                     scope.Emit,
			Reconcile:                reconcile,
			HostArchitecture:         dependencies.HostArchitecture,
			NewID:                    dependencies.NewID,
			Now:                      dependencies.Now,
		})
		images := NewImageService(ImageServiceConfig{
			BuildResolved:  imageResourceService.Build,
			ListResolved:   store.ListImages,
			Resolve:        store.ResolveImage,
			ResolveChain:   store.ResolveImageChain,
			DeleteResolved: imageResourceService.Delete,
			PruneResolved:  imageResourceService.Prune,
			ExportResolved: imageResourceService.Export,
			ImportResolved: imageResourceService.Import,
			LoginResolved:  registryCredentials.Login,
			LogoutResolved: registryCredentials.Logout,
			PushResolved:   registryTransfer.Push,
			PullResolved:   registryTransfer.Pull,
			Emit:           scope.Emit,
			Reconcile:      reconcile,
		})
		return Runtime{Store: store, Machines: machines, Images: images, Close: store.Close}, nil
	}
}
