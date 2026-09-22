// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package app composes scoped application services independently from command
// syntax and presentation adapters.
package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/nvidia-dev/vmctl/internal/backend"
	"github.com/nvidia-dev/vmctl/internal/clients/godevice"
	"github.com/nvidia-dev/vmctl/internal/commandlog"
	"github.com/nvidia-dev/vmctl/internal/device"
	"github.com/nvidia-dev/vmctl/internal/devicepackage"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/internal/firmwarepackage"
	"github.com/nvidia-dev/vmctl/internal/identity"
	vmimage "github.com/nvidia-dev/vmctl/internal/image"
	"github.com/nvidia-dev/vmctl/internal/lifecycle"
	vmmedia "github.com/nvidia-dev/vmctl/internal/media"
	"github.com/nvidia-dev/vmctl/internal/network"
	"github.com/nvidia-dev/vmctl/internal/ociregistry"
	"github.com/nvidia-dev/vmctl/internal/pairing"
	vmstack "github.com/nvidia-dev/vmctl/internal/stack"
	"github.com/nvidia-dev/vmctl/internal/state"
	"github.com/nvidia-dev/vmctl/internal/vmdconfig"
	vmvolume "github.com/nvidia-dev/vmctl/internal/volume"
)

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
		var store *state.Store
		var closeStore func() error
		var err error
		if dependencies.OpenStore != nil {
			store, closeStore, err = dependencies.OpenStore(scope.StateDir, config)
		} else {
			store, err = state.New(scope.StateDir, config)
			if store != nil {
				closeStore = store.Close
			}
		}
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
		deviceService := &device.Service{Store: store, Build: godevice.Build}
		devicePackages, err := devicepackage.New(store)
		if err != nil {
			return Runtime{}, errors.Join(err, closeStore())
		}
		firmwarePackages, err := firmwarepackage.New(store)
		if err != nil {
			return Runtime{}, errors.Join(err, closeStore())
		}
		deviceService.Packages = devicePackages
		resourceService := lifecycle.NewMachineService(store, dependencies.Disk, dependencies.Backend, networkManager, config)
		resourceService.SetStartCheck(func(ctx context.Context, machine domain.Machine) error {
			if err := firmwarePackages.CheckMachine(ctx, machine); err != nil {
				return err
			}
			if dependencies.QEMUVersion != nil {
				return deviceStartCheck(deviceService, dependencies.QEMUVersion, scope.Emit)(ctx, machine)
			}
			return nil
		})
		recoverRestart := func(ctx context.Context, target string) error {
			_, err := resourceService.ReconcileRestart(ctx, target)
			return err
		}
		var reconcile ReconcileRuntime
		if dependencies.Reconciler != nil {
			reconcile = dependencies.Reconciler(store, networkManager, recoverRestart)
		}
		var reconcileMachine func(context.Context, string) error
		if dependencies.ReconcileMachine != nil {
			reconcileMachine = func(ctx context.Context, target string) error {
				return dependencies.ReconcileMachine(ctx, scope, target)
			}
		}
		var requestReconcile func()
		if scope.DaemonRequest && dependencies.RequestReconcile != nil {
			requestReconcile = func() {
				dependencies.RequestReconcile(store.Dir(), config)
			}
		}
		var waitReady WaitMachineReady
		if dependencies.Readiness != nil {
			waitReady = dependencies.Readiness(store, scope.Emit)
		}
		var observeHealth ObserveMachineHealth
		if dependencies.Health != nil {
			observeHealth = dependencies.Health(store, scope.Emit)
		}
		imageBuilder := dependencies.ImageBuilder
		if dependencies.ImageBuilderFactory != nil {
			imageBuilder = dependencies.ImageBuilderFactory(scope)
		}
		imageResourceService := vmimage.NewImageService(store, resourceService, imageBuilder, config)
		registryCredentials := ociregistry.NewCredentialService()
		registryTransfer := ociregistry.NewTransferService(store.Dir(), imageResourceService, config)
		networkResourceService := network.NewNetworkService(store, networkManager)
		volumeResourceService := vmvolume.NewService(store)
		mediaResourceService := vmmedia.NewService(store)
		resourceService.SetMediaCleaner(mediaResourceService)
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
		var copyFiles CopyResolvedMachineFiles
		if dependencies.Copy != nil {
			copyFiles = dependencies.Copy(store, scope)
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
			CopyFilesResolved:          copyFiles,
			AttachNetworkResolved:      resourceService.AttachNetwork,
			DetachNetworkResolved:      resourceService.DetachNetwork,
			DetachRequiresRestart:      resourceService.NetworkDetachRequiresRestart,
			DetachConfigDriveResolved:  resourceService.DetachConfigDrive,
			Emit:                       scope.Emit,
			Reconcile:                  reconcile,
			ReconcileMachine:           reconcileMachine,
			RequestReconcile:           requestReconcile,
			HostArchitecture:           dependencies.HostArchitecture,
			AllowReadinessWithoutProbe: dependencies.AllowReadinessWithoutProbe,
			NewID:                      dependencies.NewID,
			Now:                        dependencies.Now,
			ManagedSSHPublicKey:        resolveManagedSSHPublicKey,
		})
		images := NewImageService(ImageServiceConfig{
			VMDConfig:       config,
			BuildResolved:   imageResourceService.Build,
			TagResolved:     imageResourceService.Tag,
			ListResolved:    store.ListImages,
			Resolve:         store.ResolveImage,
			ResolveChain:    store.ResolveImageChain,
			DeleteResolved:  imageResourceService.Delete,
			PruneResolved:   imageResourceService.Prune,
			ExportResolved:  imageResourceService.Export,
			ImportResolved:  imageResourceService.Import,
			LoginResolved:   registryCredentials.Login,
			LogoutResolved:  registryCredentials.Logout,
			PushResolved:    registryTransfer.Push,
			PullResolved:    registryTransfer.Pull,
			InspectResolved: registryTransfer.Inspect,
			Emit:            scope.Emit,
			Reconcile:       reconcile,
		})
		system := NewSystemService(SystemServiceConfig{
			VMDConfig: config, Reconcile: reconcile,
			PruneImages: imageResourceService.PruneUnused,
			PruneFailureBundles: func(ctx context.Context) ([]string, error) {
				return commandlog.PruneFailureBundles(ctx, filepath.Join(store.Dir(), "failures", "image-build"))
			},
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
			ConfigurePowerBinding:  mediaResourceService.ConfigurePowerBinding,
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
		stackResourceService.RemoveDevice = deviceService.Remove
		stacks := NewStackService(StackServiceConfig{
			Devices:                   deviceService,
			FirmwarePackages:          firmwarePackages,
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
			LookupEnv:                  environmentLookup(scope.Environment),
			HostArchitecture:           dependencies.HostArchitecture,
			AllowReadinessWithoutProbe: dependencies.AllowReadinessWithoutProbe,
			ManagedSSHPublicKey:        resolveManagedSSHPublicKey,
		})
		return Runtime{ensureDeviceOn: resourceService.EnsureDeviceOn, StateDir: store.Dir(), VMDConfig: config, Machines: machines, Images: images, System: system, Networks: networks, Volumes: volumes, Devices: deviceService, DevicePackages: devicePackages, FirmwarePackages: firmwarePackages, Pairing: pairs, Stacks: stacks, Host: hostService, Daemon: daemonService, Completion: completion, Vsock: vsockService, Close: closeStore}, nil
	}
}

func environmentLookup(environment []string) func(string) (string, bool) {
	if environment == nil {
		return os.LookupEnv
	}
	return func(name string) (string, bool) {
		prefix := name + "="
		for index := len(environment) - 1; index >= 0; index-- {
			if strings.HasPrefix(environment[index], prefix) {
				return strings.TrimPrefix(environment[index], prefix), true
			}
		}
		return "", false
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
