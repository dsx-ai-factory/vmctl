// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"

	qemubackend "github.com/nvidia-dev/vmctl/internal/backend/qemu"
	vmbuild "github.com/nvidia-dev/vmctl/internal/build"
	toolip "github.com/nvidia-dev/vmctl/internal/clients/ip"
	toolpacker "github.com/nvidia-dev/vmctl/internal/clients/packer"
	toolqemu "github.com/nvidia-dev/vmctl/internal/clients/qemu"
	toolqemuimg "github.com/nvidia-dev/vmctl/internal/clients/qemuimg"
	toolsystemd "github.com/nvidia-dev/vmctl/internal/clients/systemd"
	toolwireguard "github.com/nvidia-dev/vmctl/internal/clients/wireguard"
	"github.com/nvidia-dev/vmctl/internal/device"
	"github.com/nvidia-dev/vmctl/internal/devicelifecycle"
	"github.com/nvidia-dev/vmctl/internal/devicepackage"
	"github.com/nvidia-dev/vmctl/internal/disk"
	"github.com/nvidia-dev/vmctl/internal/host"
	vmimage "github.com/nvidia-dev/vmctl/internal/image"
	"github.com/nvidia-dev/vmctl/internal/lifecycle"
	"github.com/nvidia-dev/vmctl/internal/logging"
	vmmedia "github.com/nvidia-dev/vmctl/internal/media"
	"github.com/nvidia-dev/vmctl/internal/network"
	"github.com/nvidia-dev/vmctl/internal/pairing"
	"github.com/nvidia-dev/vmctl/internal/reconcile"
	vmstack "github.com/nvidia-dev/vmctl/internal/stack"
	"github.com/nvidia-dev/vmctl/internal/state"
	"github.com/nvidia-dev/vmctl/internal/vmd"
	"github.com/nvidia-dev/vmctl/internal/vmdconfig"
	vmvolume "github.com/nvidia-dev/vmctl/internal/volume"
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
	deviceLifecycle := &devicelifecycle.Service{Open: func(directory string, config vmdconfig.VMDConfig) (*state.Store, func() error, error) {
		if err := validateStartupState(directory); err != nil {
			return nil, nil, err
		}
		return stores.Open(directory, config)
	}}
	if client, ok := qemu.Client.(*toolqemu.Live); ok {
		client.ObserveBeforeStart = deviceLifecycle.BeforeStart
	}
	deviceLifecycle.Ensure = func(ctx context.Context, store *state.Store, target string, authorize func(context.Context) error, config vmdconfig.VMDConfig) error {
		networks := network.NewRuntimeServices(store, config)
		resources := lifecycle.NewMachineService(store, nil, qemu, networks.Attachments, config)
		packages, err := devicepackage.New(store)
		if err != nil {
			return err
		}
		devices := &device.Service{Store: store, Packages: packages}
		resources.SetStartCheck(deviceStartCheck(devices, qemu.Version, nil))
		_, err = resources.EnsureDeviceOn(ctx, target, authorize)
		return err
	}
	disks := disk.NewCloner(toolqemuimg.NewLive())
	vsockDialer := vsock.Dialer{}
	priority := reconcile.NewBackgroundPriority(0)
	var monitor *reconcile.RuntimeExitMonitor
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
		mediaService := vmmedia.NewService(store)
		resources := lifecycle.NewMachineService(store, nil, qemu, networks.Attachments, directoryConfig)
		resources.SetMediaCleaner(mediaService)
		packages, err := devicepackage.New(store)
		if err != nil {
			return reconcile.StartupRuntime{}, errors.Join(err, release())
		}
		devices := device.Service{Store: store, Packages: packages}
		resources.SetStartCheck(deviceStartCheck(&devices, qemu.Version, nil))
		machines.Restart = func(ctx context.Context, target string) error {
			_, err := resources.ReconcileRestart(ctx, target)
			return err
		}
		anchors := reconcile.AnchorReconciler{Store: store, IP: ip}
		volumes := vmvolume.NewService(store)
		networkResources := network.NewNetworkService(store, networks.Attachments)
		exports := network.NewExportService(store, networks.Exports)
		links := network.NewLinkService(store, networks.Links, exports)
		stackRuntime := NewStackRuntime(StackRuntimeConfig{
			VMDConfig: directoryConfig, Store: store,
			StopMachine: resources.Stop, KillMachine: resources.Kill, DestroyMachine: resources.Destroy,
			DestroyVolume: volumes.Destroy, DestroyNetwork: networkResources.Destroy, RemoveNetworkLink: links.RemoveOwned,
		})
		stacks := vmstack.NewStackService(store, stackRuntime)
		stacks.RemoveDevice = devices.Remove
		return reconcile.StartupRuntime{
			Reconcile: func(ctx context.Context) error {
				if monitor != nil {
					defer monitor.Request(directory, directoryConfig)
				}
				ctx = logging.WithLogger(ctx, logger)
				if err := mediaService.Reconcile(ctx); err != nil {
					return err
				}
				if err := stacks.Reconcile(ctx); err != nil {
					return err
				}
				if err := devices.Reconcile(ctx); err != nil {
					return err
				}
				if err := machines.Reconcile(ctx); err != nil {
					return err
				}
				return anchors.Reconcile(ctx)
			},
			ReconcileMachine: func(ctx context.Context, machineID string) error {
				if monitor != nil {
					defer monitor.Request(directory, directoryConfig)
				}
				return machines.ReconcileMachine(logging.WithLogger(ctx, logger), machineID)
			},
			Close: release,
		}, nil
	}
	reconcileMachine := func(ctx context.Context, scope Scope, machineID string) (returnErr error) {
		runtime, err := openReconcileRuntime(scope.StateDir, scope.VMDConfig)
		if err != nil {
			return err
		}
		defer func() {
			if runtime.Close != nil {
				returnErr = errors.Join(returnErr, runtime.Close())
			}
		}()
		if runtime.ReconcileMachine == nil {
			return errors.New("machine reconciliation operation is unavailable")
		}
		return runtime.ReconcileMachine(ctx, machineID)
	}
	background := reconcile.NewBackgroundService(openReconcileRuntime, priority)
	monitor = reconcile.NewRuntimeExitMonitor(stores.Open, background.Request, priority)
	monitor.RequestMachineReconcile = background.RequestMachine
	var factory RuntimeFactory
	factory = NewRuntimeFactory(RuntimeDependencies{
		OpenStore:   stores.Open,
		Backend:     qemu,
		QEMUVersion: qemu.Version,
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
		ReconcileMachine: reconcileMachine,
		RequestReconcile: background.Request,
		Readiness:        newProbeReadinessFactory(vsock.Dialer{}),
		Health:           newProbeHealthFactory(vsock.Dialer{}),
		Shell:            newLiveShellFactory(),
		Copy:             newLiveCopyFactory(),
		ImageBuilderFactory: func(scope Scope) vmimage.Builder {
			return vmbuild.NewPackerWithClient(toolpacker.NewLive(scope.Stdout, scope.Stderr))
		},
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
			server.SetCommandRunner(prioritizedDaemonCommandRunner(runner, priority, monitor.Request))
			server.SetPowerExecutor(powerExecutor{factory: factory, stderr: os.Stderr, priority: priority, requestMonitor: monitor.Request})
			server.SetStorePool(stores)
			server.SetPowerReconcileRequester(background.RequestMachine)
			server.SetLogFile(os.Stderr)
			deviceLifecycle.Registry = server.Registry
			server.Ready = toolsystemd.NotifyReady
			server.Background = func(ctx context.Context) error {
				if err := deviceLifecycle.Prepare(ctx); err != nil {
					return err
				}
				return runDaemonBackgroundServices(ctx, background.Run, monitor.Run, deviceLifecycle.Run)
			}
			mediaStartup := reconcile.StartupService{
				PerDirectoryTimeout: scope.VMDConfig.StartupReconciliationTimeout,
				Registry:            server.Registry,
				Open: func(directory string, directoryConfig vmdconfig.VMDConfig) (reconcile.StartupRuntime, error) {
					if err := validateStartupState(directory); err != nil {
						return reconcile.StartupRuntime{}, err
					}
					store, release, err := stores.Open(directory, directoryConfig)
					if err != nil {
						return reconcile.StartupRuntime{}, err
					}
					mediaService := vmmedia.NewService(store)
					return reconcile.StartupRuntime{Reconcile: mediaService.Reconcile, Close: release}, nil
				},
			}
			startup := reconcile.StartupScheduler{
				Registry: server.Registry,
				Request:  background.Request,
			}
			server.Startup = func(ctx context.Context) ([]error, error) {
				mediaReport, err := mediaStartup.Reconcile(ctx)
				if err != nil {
					return mediaReport.Warnings, err
				}
				report, err := startup.Schedule(ctx)
				return append(mediaReport.Warnings, report.Warnings...), err
			}
			return NewDaemonService(DaemonServiceConfig{
				InstallResolved: setup.Install, UninstallResolved: setup.Uninstall,
				ServeResolved: server.Serve, ServeCommandsResolved: server.ServeCommands,
			})
		},
		DialVsock:        vsockDialer.DialContext,
		HostArchitecture: runtime.GOARCH,
	})
	return factory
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

func runDaemonBackgroundServices(ctx context.Context, services ...func(context.Context) error) error {
	if len(services) == 0 {
		return errors.New("daemon background services are unavailable")
	}
	for _, service := range services {
		if service == nil {
			return errors.New("daemon background service is unavailable")
		}
	}
	serviceCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	type result struct {
		index int
		err   error
	}
	results := make(chan result, len(services))
	for index, service := range services {
		go func(index int, service func(context.Context) error) {
			results <- result{index: index, err: service(serviceCtx)}
		}(index, service)
	}
	completed := make([]bool, len(services))
	var failures []error
	for range services {
		result := <-results
		if completed[result.index] {
			failures = append(failures, fmt.Errorf("daemon background service %d reported completion more than once", result.index))
			continue
		}
		completed[result.index] = true
		if context.Cause(ctx) == nil {
			if result.err == nil {
				result.err = fmt.Errorf("daemon background service %d stopped unexpectedly", result.index)
			}
			cancel()
		}
		if result.err != nil && !errors.Is(result.err, context.Cause(serviceCtx)) {
			failures = append(failures, result.err)
		}
	}
	return errors.Join(failures...)
}

func prioritizedDaemonCommandRunner(runner vmd.CommandRunner, priority *reconcile.BackgroundPriority, requestMonitor func(string, vmdconfig.VMDConfig)) vmd.CommandRunner {
	if runner == nil {
		return nil
	}
	return func(ctx context.Context, invocation vmd.CommandInvocation) (int, error) {
		priority.NotifyForeground(invocation.StateDir)
		exitCode, err := runner(ctx, invocation)
		priority.NotifyForeground(invocation.StateDir)
		if requestMonitor != nil {
			requestMonitor(invocation.StateDir, invocation.Configuration)
		}
		return exitCode, err
	}
}
