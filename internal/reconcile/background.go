// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package reconcile

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/NVIDIA/vmctl/internal/diagnostic"
	"github.com/NVIDIA/vmctl/internal/logging"
	"github.com/NVIDIA/vmctl/internal/vmdconfig"
)

type backgroundRequest struct {
	directory string
	machineID string
	config    vmdconfig.VMDConfig
}

type backgroundRequestKey struct {
	directory string
	machineID string
}

// BackgroundService coalesces reconciliation requests by state directory and
// performs them outside command request lifetimes.
type BackgroundService struct {
	Open StartupRuntimeFactory

	mu           sync.Mutex
	pending      map[backgroundRequestKey]vmdconfig.VMDConfig
	pendingOrder []backgroundRequestKey
	activeExact  map[backgroundRequestKey]chan struct{}
	wake         chan struct{}
}

func NewBackgroundService(open StartupRuntimeFactory) *BackgroundService {
	return &BackgroundService{Open: open}
}

// ActiveMachineDone returns a completion signal for the current machine job.
// A nil signal means that no exact job is running for this machine.
func (s *BackgroundService) ActiveMachineDone(directory, machineID string) <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.activeExact[backgroundRequestKey{directory: directory, machineID: machineID}]
}

// Request schedules one pass. Repeated requests for the same directory before
// it is selected for work collapse into one pass with the newest config.
func (s *BackgroundService) Request(directory string, config vmdconfig.VMDConfig) {
	s.request(directory, "", config)
}

// RequestMachine schedules one exact machine reconciliation. Exact requests
// remain ahead of full directory sweeps so failure recovery is not delayed by
// an already queued maintenance pass.
func (s *BackgroundService) RequestMachine(directory string, config vmdconfig.VMDConfig, machineID string) {
	s.request(directory, strings.TrimSpace(machineID), config)
}

func (s *BackgroundService) request(directory, machineID string, config vmdconfig.VMDConfig) {
	directory = strings.TrimSpace(directory)
	if directory == "" {
		return
	}
	s.mu.Lock()
	s.initializeLocked()
	s.enqueueLocked(backgroundRequestKey{directory: directory, machineID: machineID}, config)
	wake := s.wake
	s.mu.Unlock()
	select {
	case wake <- struct{}{}:
	default:
	}
}

// Run processes requests until the daemon context is canceled. A failure in
// one state directory is recoverable: it is logged before work continues.
func (s *BackgroundService) Run(ctx context.Context) error {
	if s == nil || s.Open == nil {
		return errors.New("background reconciliation runtime factory is unavailable")
	}
	s.mu.Lock()
	s.initializeLocked()
	wake := s.wake
	s.mu.Unlock()
	var workers sync.WaitGroup
	defer workers.Wait()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-wake:
		}
		for {
			if ctx.Err() != nil {
				return nil
			}
			request, ok := s.take()
			if !ok {
				break
			}
			if request.machineID != "" {
				key := backgroundRequestKey{directory: request.directory, machineID: request.machineID}
				s.mu.Lock()
				s.activeExact[key] = make(chan struct{})
				s.mu.Unlock()
				workers.Add(1)
				go func() {
					defer workers.Done()
					s.runRequest(ctx, request)
					s.mu.Lock()
					// take excludes active keys until this worker releases its slot.
					close(s.activeExact[key])
					delete(s.activeExact, key)
					s.mu.Unlock()
					select {
					case wake <- struct{}{}:
					default:
					}
				}()
				continue
			}
			s.runRequest(ctx, request)
		}
	}
}

func (s *BackgroundService) runRequest(ctx context.Context, request backgroundRequest) {
	for attempt := 0; ; attempt++ {
		err := s.reconcile(ctx, request)
		if err == nil || ctx.Err() != nil {
			return
		}
		// Directory sweeps must yield to other registered directories. The
		// runtime monitor schedules accepted boots as exact machine requests.
		if request.machineID == "" {
			logging.Warn(ctx, "background runtime reconciliation failed", "state_directory", request.directory, "error", err)
			return
		}
		delay := 100 * time.Millisecond
		for n := 0; n < attempt && delay < 5*time.Second; n++ {
			delay *= 2
		}
		if delay > 5*time.Second {
			delay = 5 * time.Second
		}
		logging.Warn(ctx, "background runtime reconciliation failed; retrying", "state_directory", request.directory, "machine_id", request.machineID, "retry_count", attempt+1, "retry_after", delay, "next_action", "observe accepted runtime", "error", err)
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

func (s *BackgroundService) initializeLocked() {
	if s.pending == nil {
		s.pending = make(map[backgroundRequestKey]vmdconfig.VMDConfig)
	}
	if s.activeExact == nil {
		s.activeExact = make(map[backgroundRequestKey]chan struct{})
	}
	if s.wake == nil {
		s.wake = make(chan struct{}, 1)
	}
}

func (s *BackgroundService) take() (backgroundRequest, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.pending) == 0 {
		return backgroundRequest{}, false
	}
	// Preserve arrival order within each priority class. Exact machine work
	// is selected before a queued directory sweep. Active jobs run to completion.
	exactPending := false
	exactIndex, fullIndex := -1, -1
	for index, key := range s.pendingOrder {
		if key.machineID != "" {
			exactPending = true
		}
		if _, active := s.activeExact[key]; active {
			continue
		}
		if key.machineID != "" && exactIndex < 0 {
			exactIndex = index
		} else if key.machineID == "" && fullIndex < 0 {
			fullIndex = index
		}
	}
	index := exactIndex
	if index < 0 {
		if exactPending || len(s.activeExact) != 0 || fullIndex < 0 {
			return backgroundRequest{}, false
		}
		index = fullIndex
	}
	key := s.pendingOrder[index]
	s.pendingOrder = slices.Delete(s.pendingOrder, index, index+1)
	config := s.pending[key]
	delete(s.pending, key)
	return backgroundRequest{directory: key.directory, machineID: key.machineID, config: config}, true
}

func (s *BackgroundService) reconcile(ctx context.Context, request backgroundRequest) error {
	runtime, err := s.Open(request.directory, request.config)
	if err != nil {
		return fmt.Errorf("open state directory for background reconciliation: %w", err)
	}
	timeout := request.config.ReconciliationTimeout
	if timeout <= 0 {
		timeout = vmdconfig.Default().ReconciliationTimeout
	}
	reconcileCtx, cancel := context.WithTimeout(ctx, timeout)
	var reconcileErr error
	if request.machineID != "" {
		if runtime.ReconcileMachine == nil {
			reconcileErr = errors.New("background machine reconciliation operation is unavailable")
		} else {
			reconcileErr = runtime.ReconcileMachine(reconcileCtx, request.machineID)
		}
	} else if runtime.Reconcile == nil {
		reconcileErr = errors.New("background reconciliation operation is unavailable")
	} else {
		reconcileErr = runtime.Reconcile(reconcileCtx)
	}
	reconcileErr = diagnostic.WithTimeoutSetting(ctx, reconcileCtx, reconcileErr, "reconciliation", timeout)
	cancel()
	var closeErr error
	if runtime.Close != nil {
		closeErr = runtime.Close()
	}
	if ctx.Err() != nil {
		if errors.Is(reconcileErr, ctx.Err()) {
			reconcileErr = nil
		} else if cause := context.Cause(ctx); cause != nil && errors.Is(reconcileErr, cause) {
			reconcileErr = nil
		}
	}
	if reconcileErr != nil {
		reconcileErr = fmt.Errorf("reconcile state directory in background: %w", reconcileErr)
	}
	if closeErr != nil {
		closeErr = fmt.Errorf("close state directory after background reconciliation: %w", closeErr)
	}
	return errors.Join(reconcileErr, closeErr)
}

// enqueueLocked preserves waiting work when updates coalesce or a pass retries.
func (s *BackgroundService) enqueueLocked(key backgroundRequestKey, config vmdconfig.VMDConfig) {
	if _, exists := s.pending[key]; !exists {
		s.pendingOrder = append(s.pendingOrder, key)
	}
	s.pending[key] = config
}
