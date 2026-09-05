// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package reconcile

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/nvidia-dev/vmctl/internal/logging"
	"github.com/nvidia-dev/vmctl/internal/vmdconfig"
)

type backgroundRequest struct {
	directory string
	config    vmdconfig.VMDConfig
}

// BackgroundService coalesces reconciliation requests by state directory and
// performs them outside command request lifetimes.
type BackgroundService struct {
	Open StartupRuntimeFactory

	mu      sync.Mutex
	pending map[string]vmdconfig.VMDConfig
	wake    chan struct{}
}

func NewBackgroundService(open StartupRuntimeFactory) *BackgroundService {
	return &BackgroundService{
		Open:    open,
		pending: make(map[string]vmdconfig.VMDConfig),
		wake:    make(chan struct{}, 1),
	}
}

// Request schedules one pass. Repeated requests for the same directory before
// it is selected for work collapse into one pass with the newest config.
func (s *BackgroundService) Request(directory string, config vmdconfig.VMDConfig) {
	directory = strings.TrimSpace(directory)
	if directory == "" {
		return
	}
	s.mu.Lock()
	s.initializeLocked()
	s.pending[directory] = config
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
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-wake:
		}
		for {
			request, ok := s.take()
			if !ok {
				break
			}
			if err := s.reconcile(ctx, request); err != nil {
				logging.Warn(ctx, "background runtime reconciliation failed", "state_directory", request.directory, "error", err)
			}
			if ctx.Err() != nil {
				return nil
			}
		}
	}
}

func (s *BackgroundService) initializeLocked() {
	if s.pending == nil {
		s.pending = make(map[string]vmdconfig.VMDConfig)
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
	directories := make([]string, 0, len(s.pending))
	for directory := range s.pending {
		directories = append(directories, directory)
	}
	sort.Strings(directories)
	directory := directories[0]
	config := s.pending[directory]
	delete(s.pending, directory)
	return backgroundRequest{directory: directory, config: config}, true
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
	if runtime.Reconcile == nil {
		reconcileErr = errors.New("background reconciliation operation is unavailable")
	} else {
		reconcileErr = runtime.Reconcile(reconcileCtx)
	}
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
