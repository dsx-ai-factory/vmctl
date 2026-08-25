// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"os"
	"path/filepath"
	"runtime"

	qemubackend "github.com/awrenn/vm/internal/backend/qemu"
	vmbuild "github.com/awrenn/vm/internal/build"
	toolqemuimg "github.com/awrenn/vm/internal/clients/qemuimg"
	toolsystemd "github.com/awrenn/vm/internal/clients/systemd"
	"github.com/awrenn/vm/internal/disk"
	"github.com/awrenn/vm/internal/host"
	"github.com/awrenn/vm/internal/network"
	"github.com/awrenn/vm/internal/pairing"
	"github.com/awrenn/vm/internal/reconcile"
	"github.com/awrenn/vm/internal/state"
	"github.com/awrenn/vm/internal/vmd"
	"github.com/awrenn/vm/internal/vsock"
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
			return NewDaemonService(DaemonServiceConfig{
				InstallResolved: setup.Install, UninstallResolved: setup.Uninstall,
				ServeResolved: server.Serve, ServeCommandsResolved: server.ServeCommands,
			})
		},
		DialVsock:        vsockDialer.DialContext,
		HostArchitecture: runtime.GOARCH,
	})
}

func defaultQEMURuntimeDir() string {
	base := os.Getenv("XDG_RUNTIME_DIR")
	if base == "" {
		return ""
	}
	return filepath.Join(base, "vm")
}
