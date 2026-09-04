// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package app composes scoped application services independently from command
// syntax and presentation adapters.
package app

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/nvidia-dev/vmctl/internal/backend"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/internal/identity"
	vmimage "github.com/nvidia-dev/vmctl/internal/image"
	"github.com/nvidia-dev/vmctl/internal/lifecycle"
	"github.com/nvidia-dev/vmctl/internal/network"
	"github.com/nvidia-dev/vmctl/internal/ociregistry"
	"github.com/nvidia-dev/vmctl/internal/pairing"
	"github.com/nvidia-dev/vmctl/internal/reconcile"
	vmstack "github.com/nvidia-dev/vmctl/internal/stack"
	"github.com/nvidia-dev/vmctl/internal/state"
	"github.com/nvidia-dev/vmctl/internal/vmdconfig"
	vmvolume "github.com/nvidia-dev/vmctl/internal/volume"
)

// Scope contains the resolved configuration shared by services in one
// application invocation. Context cancellation and deadlines remain in the
// context.Context passed to each operation.
type Scope struct {
	StateDir    string
	WorkingDir  string
	ProcessOnly bool
	VMDConfig   vmdconfig.VMDConfig
	Stdin       io.Reader
	Stdout      io.Writer
	Stderr      io.Writer
	Emit        EmitEvent
}

type EventKind string

const (
	EventMachineWaiting       EventKind = "machine-waiting"
	EventMachineHealthWaiting EventKind = "machine-health-waiting"
	EventWarning              EventKind = "warning"
	EventImageExporting       EventKind = "image-exporting"
	EventImagePushing         EventKind = "image-pushing"
	EventImagePulling         EventKind = "image-pulling"
	EventNetworkExportDrift   EventKind = "network-export-drift"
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
	StateDir   string
	VMDConfig  vmdconfig.VMDConfig
	Machines   MachineService
	Images     ImageService
	Networks   NetworkService
	Volumes    VolumeService
	Pairing    PairingService
	Stacks     StackService
	Host       HostService
	Daemon     DaemonService
	Completion CompletionService
	Vsock      VsockService
	Close      func() error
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

// ReconcilerFactory constructs the scoped reconciler after the network
// runtime is known.
type ReconcilerFactory func(*state.Store, network.Manager, reconcile.RestartReconciler) ReconcileRuntime

// WaitMachineReady waits using the first context and persists its observation
// using the second, invocation-scoped context. Keeping those lifetimes
// separate allows a timed-out probe result to be recorded before returning.
type WaitMachineReady func(context.Context, context.Context, domain.Machine) error

type ReadinessFactory func(*state.Store, EmitEvent) WaitMachineReady

type ObserveMachineHealth func(context.Context, context.Context, domain.Machine, bool) (domain.ProbeObservation, error)

type HealthFactory func(*state.Store, EmitEvent) ObserveMachineHealth

type ShellFactory func(*state.Store) PrepareResolvedMachineShell

type DiscoverPairEndpoints func(int) ([]pairing.EndpointCandidate, error)

type HostServiceFactory func(Scope) HostService
type DaemonServiceFactory func(Scope) DaemonService

// RuntimeDependencies contains process-level dependencies shared by the
// scoped services constructed by NewRuntimeFactory.
type RuntimeDependencies struct {
	Backend            backend.VM
	Console            backend.ConsoleOpener
	InteractiveConsole backend.ConsoleConnector
	Disk               lifecycle.MachineDisk
	ObserveDisk        ObserveMachineDisk
	Network            NetworkRuntimeFactory
	Reconciler         ReconcilerFactory
	Readiness          ReadinessFactory
	Health             HealthFactory
	Shell              ShellFactory
	ImageBuilder       vmimage.Builder
	PairEndpoints      DiscoverPairEndpoints
	PairEndpointCheck  pairing.EndpointAvailabilityChecker
	Host               HostServiceFactory
	Daemon             DaemonServiceFactory
	DialVsock          DialVsock
	HostArchitecture   string
	// AllowReadinessWithoutProbe records that the injected readiness adapter
	// can wait without a declarative guest probe.
	AllowReadinessWithoutProbe bool
	NewID                      func() (string, error)
	Now                        func() time.Time
}

// NewRuntimeFactory returns a factory that opens a store and composes the
// application services for one explicit scope.
func NewRuntimeFactory(dependencies RuntimeDependencies) RuntimeFactory {
	return func(_ context.Context, scope Scope) (Runtime, error) {
		config := normalizedVMDConfig(scope.VMDConfig)
		if err := config.Validate(); err != nil {
			return Runtime{}, err
		}
		scope.VMDConfig = config
		var hostService HostService
		if dependencies.Host != nil {
			hostService = dependencies.Host(scope)
		}
		var daemonService DaemonService
		if dependencies.Daemon != nil {
			daemonService = dependencies.Daemon(scope)
		}
		vsockService := NewVsockService(dependencies.DialVsock, config)
		if scope.ProcessOnly {
			return Runtime{VMDConfig: config, Host: hostService, Daemon: daemonService, Vsock: vsockService, Close: func() error { return nil }}, nil
		}
		if strings.TrimSpace(scope.StateDir) == "" {
			return Runtime{}, &diagnostic.Error{
				Code: diagnostic.CodeInvalidInput, Summary: "application runtime state directory is required",
				Fields: []diagnostic.Field{{Label: "expected value", Value: "a non-empty state directory path"}},
			}
		}
		store, err := state.New(scope.StateDir, config)
		if err != nil {
			return Runtime{}, err
		}
		resolveManagedSSHPublicKey := func(ctx context.Context) (string, error) {
			managedIdentity, err := identity.Ensure(ctx, filepath.Join(store.Dir(), "ssh"))
			if err != nil {
				return "", err
			}
			return managedIdentity.PublicKey, nil
		}
		var networkRuntime NetworkRuntime
		if dependencies.Network != nil {
			networkRuntime = dependencies.Network(store)
		}
		networkManager := networkRuntime.Attachments
		resourceService := lifecycle.NewMachineService(store, dependencies.Disk, dependencies.Backend, networkManager, config)
		recoverRestart := func(ctx context.Context, target string) error {
			_, err := resourceService.ReconcileRestart(ctx, target)
			return err
		}
		var reconcile ReconcileRuntime
		if dependencies.Reconciler != nil {
			reconcile = dependencies.Reconciler(store, networkManager, recoverRestart)
		}
		var waitReady WaitMachineReady
		if dependencies.Readiness != nil {
			waitReady = dependencies.Readiness(store, scope.Emit)
		}
		var observeHealth ObserveMachineHealth
		if dependencies.Health != nil {
			observeHealth = dependencies.Health(store, scope.Emit)
		}
		imageResourceService := vmimage.NewImageService(store, resourceService, dependencies.ImageBuilder, config)
		registryCredentials := ociregistry.NewCredentialService()
		registryTransfer := ociregistry.NewTransferService(store.Dir(), imageResourceService, config)
		networkResourceService := network.NewNetworkService(store, networkManager)
		volumeResourceService := vmvolume.NewService(store)
		networkExportService := network.NewExportService(store, networkRuntime.Exports)
		networkLinkService := network.NewLinkService(store, networkRuntime.Links, networkExportService)
		networkObservationService := network.NewObservationService(store, networkRuntime.Exports, reconcileRuntimeAdapter{reconcile: reconcile}, config)
		pairingResourceService := pairing.NewService(store, networkRuntime.Pairs, config)
		pairingResourceService.EndpointCheck = dependencies.PairEndpointCheck
		var openConsole OpenResolvedMachineConsole
		if dependencies.Console != nil {
			openConsole = dependencies.Console.OpenConsole
		} else if console, ok := dependencies.Backend.(backend.ConsoleOpener); ok {
			openConsole = console.OpenConsole
		}
		var connectConsole ConnectResolvedMachineConsole
		if dependencies.InteractiveConsole != nil {
			connectConsole = dependencies.InteractiveConsole.ConnectConsole
		} else if console, ok := dependencies.Backend.(backend.ConsoleConnector); ok {
			connectConsole = console.ConnectConsole
		}
		var prepareShell PrepareResolvedMachineShell
		if dependencies.Shell != nil {
			prepareShell = dependencies.Shell(store)
		}
		machines := NewMachineService(MachineServiceConfig{
			VMDConfig:      config,
			ResolveImage:   store.ResolveImage,
			ResolveMachine: store.Resolve,
			ResolveNetwork: func(ctx context.Context, name string) (domain.Network, error) {
				return network.Resolve(ctx, store, name)
			},
			CreateResolved:             resourceService.Create,
			ListResolved:               store.List,
			ObserveDisk:                dependencies.ObserveDisk,
			CloneResolved:              resourceService.Clone,
			StartResolved:              resourceService.Start,
			StopResolved:               resourceService.Stop,
			RestartResolved:            resourceService.Restart,
			KillResolved:               resourceService.Kill,
			FreezeResolved:             resourceService.Freeze,
			UnfreezeResolved:           resourceService.Unfreeze,
			DestroyResolved:            resourceService.Destroy,
			PublishResolved:            resourceService.Publish,
			UnpublishResolved:          resourceService.Unpublish,
			ListPublicationsResolved:   resourceService.ListPublications,
			WaitReady:                  waitReady,
			ObserveHealth:              observeHealth,
			OpenConsole:                openConsole,
			ConnectConsole:             connectConsole,
			PrepareShell:               prepareShell,
			AttachNetworkResolved:      resourceService.AttachNetwork,
			DetachNetworkResolved:      resourceService.DetachNetwork,
			DetachRequiresRestart:      resourceService.NetworkDetachRequiresRestart,
			Emit:                       scope.Emit,
			Reconcile:                  reconcile,
			HostArchitecture:           dependencies.HostArchitecture,
			AllowReadinessWithoutProbe: dependencies.AllowReadinessWithoutProbe,
			NewID:                      dependencies.NewID,
			Now:                        dependencies.Now,
			ManagedSSHPublicKey:        resolveManagedSSHPublicKey,
		})
		images := NewImageService(ImageServiceConfig{
			VMDConfig:      config,
			BuildResolved:  imageResourceService.Build,
			TagResolved:    imageResourceService.Tag,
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
		networks := NewNetworkService(NetworkServiceConfig{
			VMDConfig:       config,
			CreateResolved:  networkResourceService.Create,
			DestroyResolved: networkResourceService.Destroy,
			Resolve: func(ctx context.Context, target string) (domain.Network, error) {
				return network.Resolve(ctx, store, target)
			},
			ListObserved:          networkObservationService.List,
			InspectObserved:       networkObservationService.Inspect,
			ReconcileObserved:     networkObservationService.Reconcile,
			ReconcileMachine:      resourceService.ReconcileNetworkAttachments,
			ExportResolved:        networkExportService.Export,
			UnexportResolved:      networkExportService.Unexport,
			CreateLinkResolved:    networkLinkService.Create,
			ListLinksResolved:     networkLinkService.List,
			InspectLinkResolved:   networkLinkService.Inspect,
			ReconcileLinkResolved: networkLinkService.Reconcile,
			RemoveLinkResolved:    networkLinkService.Remove,
		})
		volumes := NewVolumeService(VolumeServiceConfig{
			ListResolved: store.ListVolumes, Resolve: store.ResolveVolume,
			DestroyResolved: volumeResourceService.Destroy,
		})
		pairs := NewPairingService(PairingServiceConfig{
			VMDConfig: config,
			ResolveNetwork: func(ctx context.Context, target string) (domain.Network, error) {
				return network.Resolve(ctx, store, target)
			},
			ResolvePair:       store.NetworkPair,
			OfferResolved:     pairingResourceService.Offer,
			AcceptResolved:    pairingResourceService.Accept,
			CompleteResolved:  pairingResourceService.Complete,
			ListResolved:      pairingResourceService.List,
			InspectResolved:   pairingResourceService.Inspect,
			HintResolved:      pairingResourceService.Hint,
			ReconcileResolved: pairingResourceService.Reconcile,
			CancelResolved:    pairingResourceService.Cancel,
			RemoveResolved:    pairingResourceService.Remove,
			DiscoverEndpoints: dependencies.PairEndpoints,
		})
		completion := NewCompletionService(CompletionServiceConfig{
			ListMachines: store.List, ListImages: store.ListImages, ListNetworks: store.ListNetworks,
		})
		stackRuntime := NewStackRuntime(StackRuntimeConfig{
			VMDConfig:              config,
			Store:                  store,
			CreateNetwork:          networkResourceService.Create,
			DestroyNetwork:         networkResourceService.Destroy,
			EnsureVolume:           volumeResourceService.Ensure,
			DestroyVolume:          volumeResourceService.Destroy,
			PreflightNetworkLink:   networkLinkService.Preflight,
			CreateNetworkLink:      networkLinkService.CreateOwned,
			RemoveNetworkLink:      networkLinkService.RemoveOwned,
			CreateMachine:          resourceService.Create,
			ConfigurePowerBinding:  store.ConfigurePowerBinding,
			AttachMachineNetwork:   resourceService.AttachStackNetwork,
			UpdateMachineResources: resourceService.UpdateStackResources,
			UpdateMachineNetworks:  resourceService.UpdateStackNetworks,
			StartMachine:           resourceService.Start,
			StopMachine:            resourceService.Stop,
			KillMachine:            resourceService.Kill,
			DestroyMachine:         resourceService.Destroy,
			WaitReady:              waitReady,
			ExportObserver:         networkRuntime.Exports,
			Emit:                   scope.Emit,
		})
		stackResourceService := vmstack.NewStackService(store, stackRuntime)
		stacks := NewStackService(StackServiceConfig{
			VMDConfig:                 config,
			ResolveUpResolved:         stackResourceService.ResolveUp,
			UpResolved:                stackResourceService.Up,
			ListDeploymentsResolved:   stackResourceService.ListDeployments,
			InspectDeploymentResolved: stackResourceService.InspectDeployment,
			DownRegisteredResolved:    stackResourceService.DownRegistered,
			StopResolved:              stackResourceService.Stop,
			DownResolved:              stackResourceService.Down,
			BuildImage:                images.Build,
			ResolveImage:              store.ResolveImage,
			ResolveNetwork: func(ctx context.Context, target string) (domain.Network, error) {
				return network.Resolve(ctx, store, target)
			},
			ListMachines:               store.List,
			ObserveHealth:              observeHealth,
			Reconcile:                  reconcile,
			LookupEnv:                  os.LookupEnv,
			HostArchitecture:           dependencies.HostArchitecture,
			AllowReadinessWithoutProbe: dependencies.AllowReadinessWithoutProbe,
			ManagedSSHPublicKey:        resolveManagedSSHPublicKey,
		})
		return Runtime{StateDir: store.Dir(), VMDConfig: config, Machines: machines, Images: images, Networks: networks, Volumes: volumes, Pairing: pairs, Stacks: stacks, Host: hostService, Daemon: daemonService, Completion: completion, Vsock: vsockService, Close: store.Close}, nil
	}
}

func normalizedVMDConfig(config vmdconfig.VMDConfig) vmdconfig.VMDConfig {
	if config == (vmdconfig.VMDConfig{}) {
		return vmdconfig.Default()
	}
	return config
}

type reconcileRuntimeAdapter struct {
	reconcile ReconcileRuntime
}

func (a reconcileRuntimeAdapter) Reconcile(ctx context.Context) error {
	if a.reconcile == nil {
		return nil
	}
	return a.reconcile(ctx)
}
