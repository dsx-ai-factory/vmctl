// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"

	qemubackend "github.com/nvidia-dev/vmctl/internal/backend/qemu"
	vmbuild "github.com/nvidia-dev/vmctl/internal/build"
	toolip "github.com/nvidia-dev/vmctl/internal/clients/ip"
	toolqemuimg "github.com/nvidia-dev/vmctl/internal/clients/qemuimg"
	toolsystemd "github.com/nvidia-dev/vmctl/internal/clients/systemd"
	toolwireguard "github.com/nvidia-dev/vmctl/internal/clients/wireguard"
	"github.com/nvidia-dev/vmctl/internal/disk"
	"github.com/nvidia-dev/vmctl/internal/host"
	"github.com/nvidia-dev/vmctl/internal/lifecycle"
	"github.com/nvidia-dev/vmctl/internal/logging"
	"github.com/nvidia-dev/vmctl/internal/network"
	"github.com/nvidia-dev/vmctl/internal/pairing"
	"github.com/nvidia-dev/vmctl/internal/reconcile"
	"github.com/nvidia-dev/vmctl/internal/state"
	"github.com/nvidia-dev/vmctl/internal/vmd"
	"github.com/nvidia-dev/vmctl/internal/vmdconfig"
	"github.com/nvidia-dev/vmctl/internal/vsock"
)

// NewLiveRuntimeFactory composes the production machine application service.
func NewLiveRuntimeFactory(configs ...vmdconfig.VMDConfig) RuntimeFactory {
	return NewLiveRuntimeFactoryWithCommandRunner(nil, configs...)
}

// NewLiveRuntimeFactoryWithCommandRunner composes the production application
// service and installs the daemon's in-process CLI runner.
func NewLiveRuntimeFactoryWithCommandRunner(runner vmd.CommandRunner, configs ...vmdconfig.VMDConfig) RuntimeFactory {
	config := vmdconfig.Default()
	if len(configs) > 0 && configs[0] != (vmdconfig.VMDConfig{}) {
		config = configs[0]
	}
	qemu := qemubackend.New(defaultQEMURuntimeDir(), config)
	stores := state.NewSharedStores()
	disks := disk.NewCloner(toolqemuimg.NewLive())
	vsockDialer := vsock.Dialer{}
	openReconcileRuntime := func(directory string, directoryConfig vmdconfig.VMDConfig) (reconcile.StartupRuntime, error) {
		if err := validateStartupState(directory); err != nil {
			return reconcile.StartupRuntime{}, err
		}
		store, release, err := stores.Open(directory, directoryConfig)
		if err != nil {
			return reconcile.StartupRuntime{}, err
		}
		logger, err := logging.New(os.Stderr, directoryConfig.LogLevel)
		if err != nil {
			return reconcile.StartupRuntime{}, errors.Join(err, release())
		}
		ip := toolip.NewLive(directoryConfig)
		networks := network.NewRuntimeServicesWithClients(store, ip, toolwireguard.NewLive(ip))
		machines := reconcile.New(store, networks.Attachments, qemu)
		resources := lifecycle.NewMachineService(store, nil, qemu, networks.Attachments, directoryConfig)
		machines.Restart = func(ctx context.Context, target string) error {
			_, err := resources.ReconcileRestart(ctx, target)
			return err
		}
		anchors := reconcile.AnchorReconciler{Store: store, IP: ip}
		return reconcile.StartupRuntime{
			Reconcile: func(ctx context.Context) error {
				ctx = logging.WithLogger(ctx, logger)
				if err := machines.Reconcile(ctx); err != nil {
					return err
				}
				return anchors.Reconcile(ctx)
			},
			Close: release,
		}, nil
	}
	background := reconcile.NewBackgroundService(openReconcileRuntime)
	return NewRuntimeFactory(RuntimeDependencies{
		OpenStore:   stores.Open,
		Backend:     qemu,
		Disk:        disks,
		ObserveDisk: disks.Observe,
		Network: func(store *state.Store) NetworkRuntime {
			services := network.NewRuntimeServices(store, config)
			return NetworkRuntime{Attachments: services.Attachments, Exports: services.Exports, Links: services.Links, Pairs: services.Pairs}
		},
		Reconciler: func(store *state.Store, manager network.Manager, recoverRestart reconcile.RestartReconciler) ReconcileRuntime {
			var observers []reconcile.RuntimeObserver
			if observer, ok := any(qemu).(reconcile.RuntimeObserver); ok {
				observers = append(observers, observer)
			}
			service := reconcile.New(store, manager, observers...)
			service.Restart = recoverRestart
			return service.Reconcile
		},
		RequestReconcile:  background.Request,
		Readiness:         newProbeReadinessFactory(vsock.Dialer{}),
		Health:            newProbeHealthFactory(vsock.Dialer{}),
		Shell:             newLiveShellFactory(),
		ImageBuilder:      vmbuild.NewPacker(),
		PairEndpoints:     pairing.HostEndpointDiscoverer{}.Discover,
		PairEndpointCheck: pairing.HostEndpointAvailabilityChecker{},
		Host: func(scope Scope) HostService {
			setup := host.NewSetupManager(scope.Stdout, scope.Stderr)
			readiness := host.NewReadinessService()
			return NewHostService(HostServiceConfig{
				DependenciesResolved: setup.Dependencies,
				SetupResolved:        setup.Setup,
				InspectResolved:      readiness.Inspect,
			})
		},
		Daemon: func(scope Scope) DaemonService {
			setup := vmd.NewSetupManager(toolsystemd.NewLive())
			server := vmd.NewServer(scope.Stderr, scope.VMDConfig)
			server.SetCommandRunner(runner)
			server.SetStorePool(stores)
			server.SetLogFile(os.Stderr)
			server.Ready = toolsystemd.NotifyReady
			server.Background = background.Run
			startup := reconcile.StartupScheduler{
				Registry: server.Registry,
				Request:  background.Request,
			}
			server.Startup = func(ctx context.Context) ([]error, error) {
				report, err := startup.Schedule(ctx)
				return report.Warnings, err
			}
			return NewDaemonService(DaemonServiceConfig{
				InstallResolved: setup.Install, UninstallResolved: setup.Uninstall,
				ServeResolved: server.Serve, ServeCommandsResolved: server.ServeCommands,
			})
		},
		DialVsock:        vsockDialer.DialContext,
		HostArchitecture: runtime.GOARCH,
	})
}

func validateStartupState(directory string) error {
	_, err := os.Lstat(filepath.Join(directory, "state.db"))
	return err
}

func defaultQEMURuntimeDir() string {
	base := os.Getenv("XDG_RUNTIME_DIR")
	if base == "" {
		return ""
	}
	return filepath.Join(base, "vm")
}
