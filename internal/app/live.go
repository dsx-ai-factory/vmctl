// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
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
	"github.com/nvidia-dev/vmctl/internal/network"
	"github.com/nvidia-dev/vmctl/internal/pairing"
	"github.com/nvidia-dev/vmctl/internal/reconcile"
	"github.com/nvidia-dev/vmctl/internal/state"
	"github.com/nvidia-dev/vmctl/internal/vmd"
	"github.com/nvidia-dev/vmctl/internal/vsock"
)

// NewLiveRuntimeFactory composes the production machine application service.
func NewLiveRuntimeFactory() RuntimeFactory {
	qemu := qemubackend.New(defaultQEMURuntimeDir())
	vsockDialer := vsock.Dialer{}
	return NewRuntimeFactory(RuntimeDependencies{
		Backend: qemu,
		Disk:    disk.NewCloner(toolqemuimg.NewLive()),
		Network: func(store *state.Store) NetworkRuntime {
			services := network.NewRuntimeServices(store)
			return NetworkRuntime{Attachments: services.Attachments, Exports: services.Exports, Links: services.Links, Pairs: services.Pairs}
		},
		Reconciler: func(store *state.Store, manager network.Manager) ReconcileRuntime {
			var observers []reconcile.RuntimeObserver
			if observer, ok := any(qemu).(reconcile.RuntimeObserver); ok {
				observers = append(observers, observer)
			}
			service := reconcile.New(store, manager, observers...)
			return service.Reconcile
		},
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
			server := vmd.NewServer(scope.Stderr)
			startup := reconcile.StartupService{
				Registry: server.Registry,
				Open: func(directory string) (reconcile.StartupRuntime, error) {
					if err := validateStartupState(directory); err != nil {
						return reconcile.StartupRuntime{}, err
					}
					store, err := state.New(directory)
					if err != nil {
						return reconcile.StartupRuntime{}, err
					}
					ip := toolip.NewLive()
					networks := network.NewRuntimeServicesWithClients(store, ip, toolwireguard.NewLive(ip))
					machines := reconcile.New(store, networks.Attachments, qemu)
					anchors := reconcile.AnchorReconciler{Store: store, IP: ip}
					return reconcile.StartupRuntime{
						Reconcile: func(ctx context.Context) error {
							if err := machines.Reconcile(ctx); err != nil {
								return err
							}
							return anchors.Reconcile(ctx)
						},
						Close: store.Close,
					}, nil
				},
			}
			server.Startup = func(ctx context.Context) ([]error, error) {
				report, err := startup.Reconcile(ctx)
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
