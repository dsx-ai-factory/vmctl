// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package devicecontroller supervises logical devices and their scoped lifecycle work.
package devicecontroller

import (
	"context"
	"errors"
	"net"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nvidia-dev/vmctl/internal/clients/controllerprocess"
	toolqemu "github.com/nvidia-dev/vmctl/internal/clients/qemu"
	"github.com/nvidia-dev/vmctl/internal/controllerwire"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/internal/identifier"
	"github.com/nvidia-dev/vmctl/internal/invocation"
	"github.com/nvidia-dev/vmctl/internal/logging"
	"github.com/nvidia-dev/vmctl/internal/state"
	"github.com/nvidia-dev/vmctl/internal/vmdconfig"
	"github.com/nvidia-dev/vmctl/pkg/device"
)

type Registry interface{ Directories() ([]string, error) }
type EnsureFunc func(context.Context, *state.Store, string, func(context.Context) error, vmdconfig.VMDConfig) error
type watch struct {
	ready, done chan struct{}
	cancel      context.CancelFunc
	err         error
}
type worker struct {
	epoch  string
	exited chan struct{}
	cancel context.CancelFunc
	done   chan error
}
type Service struct {
	Open     state.StoreOpener
	Registry Registry
	Ensure   EnsureFunc
	mu       sync.Mutex
	ctx      context.Context
	watches  map[string]*watch
	workers  map[string]*worker
	wg       sync.WaitGroup
}

// Prepare makes lifecycle observation available before other daemon runners
// can recover or start a machine. Run then owns cancellation and cleanup.
func (s *Service) Prepare(ctx context.Context) error {
	if s.Open == nil || s.Registry == nil || s.Ensure == nil {
		return unavailable("controller services are incomplete", nil)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ctx != nil {
		return nil
	}
	s.ctx = ctx
	s.watches = make(map[string]*watch)
	s.workers = make(map[string]*worker)
	return nil
}

func (s *Service) Run(ctx context.Context) error {
	if err := s.Prepare(ctx); err != nil {
		return err
	}
	defer func() {
		s.mu.Lock()
		for _, w := range s.watches {
			w.cancel()
		}
		for _, w := range s.workers {
			w.cancel()
		}
		s.mu.Unlock()
		s.wg.Wait()
	}()
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	for {
		if err := s.scan(ctx); err != nil {
			if ctx.Err() != nil {
				return nil
			}
			logging.Warn(ctx, "controller discovery failed; retrying", "error", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

// BeforeStart connects observation before the newly created QEMU can run CPUs.
func (s *Service) BeforeStart(ctx context.Context, request toolqemu.StartRequest, runtime toolqemu.Runtime) error {
	directory, ok := invocation.Directory(ctx)
	if !ok {
		return unavailable("controller lifecycle observation has no state directory", nil)
	}
	return s.ensureWatch(ctx, directory, request.ID, runtime.Generation, runtime.QMPPath)
}

func watchKey(directory, machine, generation string) string {
	return directory + "\x00" + machine + "\x00" + generation
}

func (s *Service) ensureWatch(ctx context.Context, directory, machine, generation, qmp string) error {
	key := watchKey(directory, machine, generation)
	s.mu.Lock()
	if s.ctx == nil || s.ctx.Err() != nil {
		s.mu.Unlock()
		return unavailable("daemon lifecycle observation is unavailable", nil)
	}
	w := s.watches[key]
	if w == nil {
		// Only the current generation of each machine needs a live observer.
		prefix := directory + "\x00" + machine + "\x00"
		for oldKey, old := range s.watches {
			if strings.HasPrefix(oldKey, prefix) && oldKey != key {
				old.cancel()
				delete(s.watches, oldKey)
			}
		}
		watchCtx, cancel := context.WithCancel(s.ctx)
		w = &watch{ready: make(chan struct{}), done: make(chan struct{}), cancel: cancel}
		s.watches[key] = w
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			err := s.runWatch(watchCtx, directory, machine, generation, qmp, w)
			s.mu.Lock()
			w.err = err
			s.mu.Unlock()
			select {
			case <-w.ready:
			default:
				close(w.ready)
			}
			close(w.done)
		}()
	}
	s.mu.Unlock()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-w.ready:
	}
	s.mu.Lock()
	err := w.err
	s.mu.Unlock()
	return err
}

func (s *Service) runWatch(ctx context.Context, directory, machine, generation, qmp string, w *watch) (returnErr error) {
	config, err := s.configuration(directory)
	if err != nil {
		return err
	}
	store, release, err := s.Open(directory, config)
	if err != nil {
		return err
	}
	defer func() { returnErr = errors.Join(returnErr, release()) }()
	return toolqemu.WatchLifecycle(ctx, toolqemu.LifecycleSocket(qmp), func(power device.MachinePowerState) error {
		if err := store.RecordDeviceLifecycleSnapshot(ctx, machine, generation, power); err != nil {
			return err
		}
		close(w.ready)
		return nil
	}, func(event toolqemu.LifecycleObservation) error {
		return store.RecordDeviceLifecycle(ctx, machine, generation, generation+"/"+event.Key, event.Kind, event.Power)
	})
}

func (s *Service) scan(ctx context.Context) error {
	directories, err := s.Registry.Directories()
	if err != nil {
		return err
	}
	seen := make(map[string]bool)
	failed := make(map[string]bool)
	observed := make(map[string]bool)
	for _, directory := range directories {
		config, devices, err := s.discover(ctx, directory)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			failed[directory] = true
			logging.Warn(ctx, "controller state inspection failed; retrying", "state directory", directory, "error", err)
			continue
		}
		for _, d := range devices {
			for _, p := range d.Ports {
				if p.MachineID != "" && slices.Contains(p.Lifecycle, "observe") {
					observed[directory+"\x00"+p.MachineID+"\x00"] = true
				}
			}
			if !d.Descriptor.Controller || d.Phase != "ready" || d.ControllerEpoch == "" {
				continue
			}
			bound := true
			for _, p := range d.Ports {
				if p.MachineID == "" {
					bound = false
				}
			}
			if !bound {
				continue
			}
			key := directory + "\x00" + d.ID
			seen[key] = true
			s.mu.Lock()
			w := s.workers[key]
			if w != nil && w.epoch != d.ControllerEpoch {
				w.cancel()
				s.mu.Unlock()
				<-w.exited
				s.mu.Lock()
				delete(s.workers, key)
				w = nil
			}
			if w == nil {
				workerCtx, cancel := context.WithCancel(ctx)
				w = &worker{epoch: d.ControllerEpoch, cancel: cancel, done: make(chan error, 1), exited: make(chan struct{})}
				s.workers[key] = w
				s.wg.Add(1)
				go func() {
					defer s.wg.Done()
					defer close(w.exited)
					w.done <- s.runWorker(workerCtx, directory, config, d)
				}()
			}
			s.mu.Unlock()
			select {
			case err := <-w.done:
				if err != nil && !errors.Is(err, context.Canceled) {
					logging.Warn(ctx, "device controller failed; run stack up to reactivate it", "device", d.Name, "error", err)
				}
			default:
			}
		}
	}
	s.mu.Lock()
	for key, w := range s.workers {
		directory, _, _ := strings.Cut(key, "\x00")
		if !seen[key] && !failed[directory] {
			w.cancel()
			s.mu.Unlock()
			<-w.exited
			s.mu.Lock()
			delete(s.workers, key)
		}
	}
	for key, w := range s.watches {
		directory, _, _ := strings.Cut(key, "\x00")
		prefix := key[:strings.LastIndex(key, "\x00")+1]
		if observed[prefix] || failed[directory] {
			continue
		}
		select {
		case <-w.done:
			delete(s.watches, key)
		default:
		}
	}
	s.mu.Unlock()
	return nil
}

func (s *Service) discover(ctx context.Context, directory string) (vmdconfig.VMDConfig, []domain.VirtualDevice, error) {
	config, err := s.configuration(directory)
	if err != nil {
		return config, nil, err
	}
	store, release, err := s.Open(directory, config)
	if err != nil {
		return config, nil, err
	}
	devices, listErr := store.ListDevices(ctx)
	return config, devices, errors.Join(listErr, release())
}

func (s *Service) runWorker(ctx context.Context, directory string, config vmdconfig.VMDConfig, d domain.VirtualDevice) (returnErr error) {
	store, release, err := s.Open(directory, config)
	if err != nil {
		return err
	}
	defer func() { returnErr = errors.Join(returnErr, release()) }()
	// Explicit reactivation may establish a fresh snapshot after an observation
	// failure. An existing worker never silently skips a broken event stream.
	s.mu.Lock()
	for _, p := range d.Ports {
		prefix := directory + "\x00" + p.MachineID + "\x00"
		for key, w := range s.watches {
			if strings.HasPrefix(key, prefix) && w.err != nil {
				w.cancel()
				delete(s.watches, key)
			}
		}
	}
	s.mu.Unlock()
	if err := store.FailInterruptedDevicePower(ctx, d.ID); err != nil {
		return err
	}
	activation, err := identifier.New()
	if err != nil {
		return err
	}
	ctx = invocation.WithProcessState(ctx, directory, os.Environ())
	ports := make(map[string]controllerwire.Port)
	for _, p := range d.Ports {
		ports[p.Name] = controllerwire.Port{ID: device.AttachmentID(p.BindingID), Grants: slices.Clone(p.Lifecycle)}
	}
	return controllerprocess.Run(ctx, d.Library, func(ctx context.Context, conn net.Conn) error {
		wire := controllerwire.New(conn, conn)
		if err := wire.Send(controllerwire.Message{Version: 1, Activation: activation, Ports: ports}); err != nil {
			return err
		}
		operations := make(map[string]<-chan error)
		var workers sync.WaitGroup
		operationCtx, cancel := context.WithCancel(ctx)
		defer func() { cancel(); workers.Wait() }()
		var lastRequestErr error
		for {
			request, err := wire.Receive()
			if err != nil {
				return errors.Join(err, lastRequestErr)
			}
			response := controllerwire.Message{}
			grant := "observe"
			if request.Method == "ensure_on" || request.Method == "wait" {
				grant = "ensure_on"
			}
			port, requestErr := store.ControllerPort(ctx, d.ID, d.ControllerEpoch, request.Port, grant)
			if requestErr == nil && port.BindingID != string(ports[request.Port].ID) {
				requestErr = &diagnostic.Error{Code: diagnostic.CodePermission, Summary: "controller attachment identity changed"}
			}
			if requestErr == nil {
				switch request.Method {
				case "observe", "next":
					response.Event, requestErr = s.observe(ctx, store, d, port, request.After)
				case "ensure_on":
					requestErr = store.AcceptDevicePower(ctx, d.ID, port.BindingID, request.RequestID)
					key := port.BindingID + "/" + request.RequestID
					if requestErr == nil && operations[key] == nil {
						done := make(chan error, 1)
						operations[key] = done
						workers.Add(1)
						go func() {
							defer workers.Done()
							done <- s.ensureOn(operationCtx, store, config, d, port, request.RequestID)
						}()
					}
				case "wait":
					key := port.BindingID + "/" + request.RequestID
					if done := operations[key]; done != nil {
						select {
						case requestErr = <-done:
							delete(operations, key)
						case <-ctx.Done():
							requestErr = ctx.Err()
						}
					} else {
						var completed bool
						completed, requestErr = store.DevicePowerResult(ctx, d.ID, port.BindingID, request.RequestID)
						if requestErr == nil && !completed {
							requestErr = unavailable("controller power operation is not executing", nil)
						}
					}
				default:
					requestErr = &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "controller request is unsupported"}
				}
			}
			lastRequestErr = requestErr
			response.Failure = controllerwire.Error(requestErr)
			if err := wire.Send(response); err != nil {
				return err
			}
			if d := diagnostic.Primary(requestErr); d != nil && d.Code == diagnostic.CodePermission {
				return requestErr
			}
		}
	})
}

func (s *Service) observe(ctx context.Context, store *state.Store, d domain.VirtualDevice, p domain.DevicePort, after uint64) (device.LifecycleEvent, error) {
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		if _, err := store.ControllerPort(ctx, d.ID, d.ControllerEpoch, p.Name, "observe"); err != nil {
			return device.LifecycleEvent{}, err
		}
		latest, err := store.DeviceLifecycle(ctx, p.MachineID, 0)
		if err != nil && !errors.Is(err, identifier.ErrNotFound) {
			return device.LifecycleEvent{}, err
		}
		pendingExit := false
		machine, err := store.Resolve(ctx, p.MachineID)
		if err != nil {
			return device.LifecycleEvent{}, err
		}
		if machine.Runtime != nil && (machine.State == domain.MachineRunning || machine.State == domain.MachineFrozen) {
			if err := s.ensureWatch(ctx, store.Dir(), machine.ID, machine.Runtime.Generation, machine.Runtime.QMPPath); err != nil {
				// A normal exit may reach QMP before runtime reconciliation.
				_, alive, inspectErr := toolqemu.InspectProcess(machine.Runtime.PIDFile)
				if inspectErr != nil {
					return device.LifecycleEvent{}, unavailable("machine process cannot be inspected", inspectErr)
				}
				if alive {
					return device.LifecycleEvent{}, err
				}
				pendingExit = true
			}
		} else if machine.State == domain.MachineStopped && machine.Runtime == nil {
			if latest.Power != device.MachinePowerOff {
				if err := store.RecordDeviceStopped(ctx, machine.ID, latest.Revision); err != nil {
					return device.LifecycleEvent{}, err
				}
			}
		}
		if pendingExit {
			select {
			case <-ctx.Done():
				return device.LifecycleEvent{}, ctx.Err()
			case <-ticker.C:
				continue
			}
		}
		event, err := store.DeviceLifecycle(ctx, p.MachineID, after)
		if err == nil {
			if after == 0 {
				event.Kind = device.LifecycleSnapshot
			}
			return event, nil
		}
		if !errors.Is(err, identifier.ErrNotFound) {
			return device.LifecycleEvent{}, err
		}
		select {
		case <-ctx.Done():
			return device.LifecycleEvent{}, ctx.Err()
		case <-ticker.C:
		}
	}
}

func (s *Service) ensureOn(ctx context.Context, store *state.Store, config vmdconfig.VMDConfig, d domain.VirtualDevice, p domain.DevicePort, request string) (returnErr error) {
	ctx, cancel := context.WithTimeout(ctx, config.ActionTimeout)
	defer cancel()
	complete, err := store.DevicePowerResult(ctx, d.ID, p.BindingID, request)
	if err != nil || complete {
		return err
	}
	defer func() {
		finalize, cancel := context.WithTimeout(context.WithoutCancel(ctx), config.FinalizationTimeout)
		defer cancel()
		returnErr = errors.Join(returnErr, store.FinishDevicePower(finalize, d.ID, p.BindingID, request, returnErr))
	}()
	release, err := store.ClaimStackOperation(ctx, d.Stack)
	if err != nil {
		return err
	}
	defer func() { returnErr = errors.Join(returnErr, release()) }()
	// Hold the other attached machines through authorization and target mutation,
	// so removing the source cannot race an already queued chip start.
	ids := make([]string, 0, len(d.Ports))
	for _, other := range d.Ports {
		if other.MachineID != p.MachineID {
			ids = append(ids, other.MachineID)
		}
	}
	slices.Sort(ids)
	for _, id := range slices.Compact(ids) {
		release, err := store.ClaimMachineOperation(ctx, id)
		if err != nil {
			return err
		}
		defer func() { returnErr = errors.Join(returnErr, release()) }()
	}
	return s.Ensure(ctx, store, p.MachineID, func(ctx context.Context) error {
		current, err := store.ControllerPort(ctx, d.ID, d.ControllerEpoch, p.Name, "ensure_on")
		if err != nil {
			return err
		}
		if current.BindingID != p.BindingID || current.MachineID != p.MachineID {
			return &diagnostic.Error{Code: diagnostic.CodePermission, Summary: "controller target identity changed"}
		}
		return nil
	}, config)
}

func unavailable(summary string, cause error) error {
	return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: summary, Cause: cause}
}

func (s *Service) configuration(directory string) (vmdconfig.VMDConfig, error) {
	if registry, ok := s.Registry.(interface {
		Configuration(string) (vmdconfig.VMDConfig, error)
	}); ok {
		return registry.Configuration(directory)
	}
	return vmdconfig.Default(), nil
}
