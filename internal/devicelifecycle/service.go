// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package devicelifecycle serves scoped lifecycle capabilities to native attachments.
package devicelifecycle

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	toolqemu "github.com/nvidia-dev/vmctl/internal/clients/qemu"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/internal/identifier"
	"github.com/nvidia-dev/vmctl/internal/invocation"
	"github.com/nvidia-dev/vmctl/internal/lifecyclewire"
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
type endpoint struct {
	epoch  string
	exited chan struct{}
	cancel context.CancelFunc
	done   chan error
}
type Service struct {
	Open      state.StoreOpener
	Registry  Registry
	Ensure    EnsureFunc
	mu        sync.Mutex
	ctx       context.Context
	watches   map[string]*watch
	endpoints map[string]*endpoint
	wg        sync.WaitGroup
}

// Prepare makes lifecycle observation available before other daemon runners
// can recover or start a machine. Run then owns cancellation and cleanup.
func (s *Service) Prepare(ctx context.Context) error {
	if s.Open == nil || s.Registry == nil || s.Ensure == nil {
		return unavailable("device lifecycle services are incomplete", nil)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ctx != nil {
		return nil
	}
	s.ctx = ctx
	s.watches = make(map[string]*watch)
	s.endpoints = make(map[string]*endpoint)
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
		for _, w := range s.endpoints {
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
			logging.Warn(ctx, "device lifecycle discovery failed; retrying", "error", err)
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
		return unavailable("device lifecycle observation has no state directory", nil)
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
			logging.Warn(ctx, "device lifecycle state inspection failed; retrying", "state directory", directory, "error", err)
			continue
		}
		for _, d := range devices {
			for _, p := range d.Ports {
				if p.MachineID != "" && slices.Contains(p.Lifecycle, "observe") {
					observed[directory+"\x00"+p.MachineID+"\x00"] = true
				}
			}
			granted := false
			for _, p := range d.Ports {
				granted = granted || len(p.Lifecycle) != 0
			}
			if !granted || d.Phase != "ready" || d.LifecycleEpoch == "" {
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
			w := s.endpoints[key]
			if w != nil && w.epoch != d.LifecycleEpoch {
				w.cancel()
				s.mu.Unlock()
				<-w.exited
				s.mu.Lock()
				delete(s.endpoints, key)
				w = nil
			}
			if w == nil {
				endpointCtx, cancel := context.WithCancel(ctx)
				w = &endpoint{epoch: d.LifecycleEpoch, cancel: cancel, done: make(chan error, 1), exited: make(chan struct{})}
				s.endpoints[key] = w
				s.wg.Add(1)
				go func() {
					defer s.wg.Done()
					defer close(w.exited)
					w.done <- s.runEndpoint(endpointCtx, directory, config, d)
				}()
			}
			s.mu.Unlock()
			select {
			case err := <-w.done:
				if err != nil && !errors.Is(err, context.Canceled) {
					logging.Warn(ctx, "device lifecycle service failed", "device", d.Name, "error", err)
				}
			default:
			}
		}
	}
	s.mu.Lock()
	for key, w := range s.endpoints {
		directory, _, _ := strings.Cut(key, "\x00")
		if !seen[key] && !failed[directory] {
			w.cancel()
			s.mu.Unlock()
			<-w.exited
			s.mu.Lock()
			delete(s.endpoints, key)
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

func (s *Service) runEndpoint(ctx context.Context, directory string, config vmdconfig.VMDConfig, d domain.VirtualDevice) (returnErr error) {
	store, release, err := s.Open(directory, config)
	if err != nil {
		return err
	}
	defer func() { returnErr = errors.Join(returnErr, release()) }()
	if err := store.FailInterruptedDevicePower(ctx, d.ID); err != nil {
		return err
	}
	path := lifecyclewire.Socket(directory, d.ID)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return unavailable("device lifecycle directory cannot be created", err)
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return unavailable("stale device lifecycle socket cannot be removed", err)
	}
	listener, err := net.Listen("unix", path)
	if err != nil {
		return unavailable("device lifecycle socket cannot be opened", err)
	}
	defer func() { returnErr = errors.Join(returnErr, listener.Close()) }()
	if err := os.Chmod(path, 0600); err != nil {
		return unavailable("device lifecycle socket cannot be protected", err)
	}
	interrupted := make(chan error, 1)
	stop := context.AfterFunc(ctx, func() { interrupted <- listener.(*net.UnixListener).SetDeadline(time.Now()) })
	defer func() {
		if !stop() {
			returnErr = errors.Join(returnErr, <-interrupted)
		}
	}()
	var sessions sync.WaitGroup
	sessionCtx, cancel := context.WithCancel(invocation.WithProcessState(ctx, directory, os.Environ()))
	defer func() { cancel(); sessions.Wait() }()
	for {
		conn, err := listener.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return unavailable("device lifecycle connection cannot be accepted", err)
		}
		sessions.Add(1)
		go func() {
			defer sessions.Done()
			if err := s.serve(sessionCtx, store, config, d, conn); err != nil {
				logging.Warn(ctx, "native device lifecycle session ended; awaiting a new attachment", "device", d.Name, "error", err)
			}
		}()
	}
}

type attachment struct{ machine, generation, binding, port string }

func (a attachment) validate(ctx context.Context, store *state.Store) error {
	m, err := store.Resolve(ctx, a.machine)
	if err != nil {
		return err
	}
	if a.generation == "" || m.Runtime == nil || m.Runtime.Generation != a.generation ||
		(m.State != domain.MachineRunning && m.State != domain.MachineFrozen) || m.Runtime.Phase != domain.RuntimeRunning {
		return &diagnostic.Error{Code: diagnostic.CodePermission, Summary: "native device attachment is no longer running"}
	}
	for _, d := range m.Devices {
		if d.Port == a.port && d.Policy.BindingID == a.binding {
			return nil
		}
	}
	return &diagnostic.Error{Code: diagnostic.CodePermission, Summary: "native device attachment identity changed"}
}

// OnAttach runs during QEMU realization, before the daemon commits the running
// runtime. Wait for that commit without blocking QEMU's realization thread.
func (a attachment) waitReady(ctx context.Context, store *state.Store) error {
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		m, err := store.Resolve(ctx, a.machine)
		if err != nil {
			return err
		}
		if m.Runtime == nil || m.Runtime.Generation != a.generation ||
			(m.Runtime.Phase != domain.RuntimePrepared && m.Runtime.Phase != domain.RuntimeLaunching) {
			return a.validate(ctx, store)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func (s *Service) serve(ctx context.Context, store *state.Store, config vmdconfig.VMDConfig, d domain.VirtualDevice, conn net.Conn) (returnErr error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	interrupted := make(chan error, 1)
	stop := context.AfterFunc(ctx, func() {
		err := conn.SetDeadline(time.Now())
		if errors.Is(err, net.ErrClosed) || errors.Is(err, io.ErrClosedPipe) {
			err = nil
		}
		interrupted <- err
	})
	defer func() {
		cancel()
		if !stop() {
			returnErr = errors.Join(returnErr, <-interrupted)
		}
		returnErr = errors.Join(returnErr, conn.Close())
	}()
	wire := lifecyclewire.New(conn, conn)
	// A dedicated reader cancels pending work immediately on QEMU/attachment exit,
	// including while the request handler is waiting on a queued power operation.
	requests := make(chan lifecyclewire.Message)
	readerDone := make(chan error, 1)
	go func() {
		defer cancel()
		for {
			req, err := wire.Receive()
			if err != nil {
				if errors.Is(err, io.EOF) || ctx.Err() != nil {
					readerDone <- nil
				} else {
					readerDone <- err
				}
				return
			}
			select {
			case requests <- req:
			case <-ctx.Done():
				readerDone <- nil
				return
			}
		}
	}()
	defer func() { cancel(); returnErr = errors.Join(returnErr, <-readerDone) }()
	var hello lifecyclewire.Message
	select {
	case <-ctx.Done():
		return nil
	case hello = <-requests:
	}

	var source attachment
	ports := make(map[string]lifecyclewire.Port)
	for _, p := range d.Ports {
		ports[p.Name] = lifecyclewire.Port{ID: device.AttachmentID(p.BindingID), Grants: slices.Clone(p.Lifecycle)}
		if p.Name == hello.Port {
			source = attachment{machine: p.MachineID, generation: hello.Generation, binding: p.BindingID, port: p.Name}
		}
	}
	if hello.Method != "attach" || source.machine == "" {
		return &diagnostic.Error{Code: diagnostic.CodePermission, Summary: "native lifecycle attachment is invalid"}
	}
	if err := source.waitReady(ctx, store); err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return wire.Send(lifecyclewire.Message{Failure: lifecyclewire.Error(err)})
	}
	activation, err := identifier.New()
	if err != nil {
		return err
	}
	if err := wire.Send(lifecyclewire.Message{Version: 1, Activation: activation, Ports: ports}); err != nil {
		return err
	}

	operations := make(map[string]<-chan error)
	var workers sync.WaitGroup
	operationCtx, cancelOperations := context.WithCancel(ctx)
	defer func() { cancelOperations(); workers.Wait() }()
	for {
		var request lifecyclewire.Message
		select {
		case <-ctx.Done():
			return nil
		case request = <-requests:
		}

		response := lifecyclewire.Message{}
		grant := "observe"
		if request.Method == "ensure_on" || request.Method == "wait" {
			grant = "ensure_on"
		}
		port, requestErr := store.DeviceLifecyclePort(ctx, d.ID, d.LifecycleEpoch, request.Port, grant)
		if requestErr == nil {
			requestErr = source.validate(ctx, store)
		}
		if requestErr == nil && port.BindingID != string(ports[request.Port].ID) {
			requestErr = &diagnostic.Error{Code: diagnostic.CodePermission, Summary: "device lifecycle attachment identity changed"}
		}
		if requestErr == nil {
			switch request.Method {
			case "observe", "next":
				response.Event, requestErr = s.observe(ctx, store, d, port, request.After, source)
			case "ensure_on":
				var created bool
				created, requestErr = store.AcceptDevicePower(ctx, d.ID, port.BindingID, request.RequestID)
				key := port.BindingID + "/" + request.RequestID
				if requestErr == nil && created {
					done := make(chan error, 1)
					operations[key] = done
					workers.Add(1)
					go func() {
						defer workers.Done()
						done <- s.ensureOn(operationCtx, store, config, d, port, request.RequestID, source)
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
					requestErr = waitPower(ctx, store, d.ID, port.BindingID, request.RequestID)
				}
			default:
				requestErr = &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "device lifecycle request is unsupported"}
			}
		}
		response.Failure = lifecyclewire.Error(requestErr)
		if err := wire.Send(response); err != nil {
			return err
		}
		if d := diagnostic.Primary(requestErr); d != nil && d.Code == diagnostic.CodePermission {
			return nil
		}
	}
}

// Replayed requests can belong to another native session. Wait on the shared
// result without gaining ownership of, or canceling, its original worker.
func waitPower(ctx context.Context, store *state.Store, id, binding, request string) error {
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		complete, err := store.DevicePowerResult(ctx, id, binding, request)
		if err != nil || complete {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func (s *Service) observe(ctx context.Context, store *state.Store, d domain.VirtualDevice, p domain.DevicePort, after uint64, source attachment) (device.LifecycleEvent, error) {
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		if err := source.validate(ctx, store); err != nil {
			return device.LifecycleEvent{}, err
		}
		if _, err := store.DeviceLifecyclePort(ctx, d.ID, d.LifecycleEpoch, p.Name, "observe"); err != nil {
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

func (s *Service) ensureOn(ctx context.Context, store *state.Store, config vmdconfig.VMDConfig, d domain.VirtualDevice, p domain.DevicePort, request string, source attachment) (returnErr error) {
	ctx, cancel := context.WithTimeout(ctx, config.ActionTimeout)
	defer cancel()
	var releaseStack func() error
	defer func() {
		finalize, cancel := context.WithTimeout(context.WithoutCancel(ctx), config.FinalizationTimeout)
		defer cancel()
		// Record completion before releasing the stack claim. Another native session
		// replaying this ID must see the original outcome before it can mutate a VM.
		returnErr = errors.Join(returnErr, store.FinishDevicePower(finalize, d.ID, p.BindingID, request, returnErr))
		if releaseStack != nil {
			returnErr = errors.Join(returnErr, releaseStack())
		}
	}()
	var err error
	releaseStack, err = store.ClaimStackOperation(ctx, d.Stack)
	if err != nil {
		return err
	}
	complete, err := store.DevicePowerResult(ctx, d.ID, p.BindingID, request)
	if err != nil || complete {
		return err
	}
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
		if err := source.validate(ctx, store); err != nil {
			return err
		}
		current, err := store.DeviceLifecyclePort(ctx, d.ID, d.LifecycleEpoch, p.Name, "ensure_on")
		if err != nil {
			return err
		}
		if current.BindingID != p.BindingID || current.MachineID != p.MachineID {
			return &diagnostic.Error{Code: diagnostic.CodePermission, Summary: "device lifecycle target identity changed"}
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
