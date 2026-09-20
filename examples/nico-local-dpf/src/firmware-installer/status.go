// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/nvidia-dev/vmctl/examples/nico-local-dpf/src/internal/installermedia"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"golang.org/x/sys/unix"
)

type statusHandler struct {
	mu     sync.RWMutex
	status installermedia.Status
	boot   func() (installermedia.Status, error)
}

func (s *statusHandler) set(status installermedia.Status) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.status = status
}

func (s *statusHandler) snapshot() installermedia.Status {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.status
}

func (s *statusHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != installermedia.StatusPath {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	status := s.snapshot()
	if s.boot != nil {
		var err error
		status, err = s.boot()
		if err != nil {
			log.Printf("firmware status unavailable: %v", err)
			http.Error(w, "installed OS status unavailable", http.StatusServiceUnavailable)
			return
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if err := json.NewEncoder(w).Encode(status); err != nil {
		log.Printf("firmware status response failed: %v", err)
	}
}

func runWithStatus(ctx context.Context, cfg configuration, args []string) error {
	statusOnly := len(args) == 1 && args[0] == "status"
	if len(args) != 0 && !statusOnly {
		return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "firmware-installer arguments are invalid", Hint: "use firmware-installer to install, or firmware-installer status for read-only boot status"}
	}
	handler := &statusHandler{status: installermedia.Status{Phase: "waiting"}}
	var work func(context.Context) error
	if statusOnly {
		// This mode never invokes the installer, writes a disk or reboots.
		handler.boot = func() (installermedia.Status, error) {
			return installedOSStatus(cfg.targetDisk, "/boot/efi/NICO/INSTALLED", rootOnDisk)
		}
	} else {
		cfg.report = handler.set
		work = func(ctx context.Context) error { return run(ctx, cfg, nil) }
	}
	listener, err := net.Listen("tcp4", ":"+installermedia.StatusPort)
	if err != nil {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "DPU firmware status listener is unavailable", Cause: err}
	}
	return serveStatus(ctx, listener, handler, work)
}

func serveStatus(ctx context.Context, listener net.Listener, handler *statusHandler, work func(context.Context) error) (result error) {
	defer func() {
		if result != nil {
			result = &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "DPU firmware status service stopped", Cause: result}
		}
	}()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 3 * time.Second,
		ReadTimeout: 5 * time.Second, WriteTimeout: 5 * time.Second, IdleTimeout: 5 * time.Second}
	served := make(chan error, 1)
	go func() { served <- server.Serve(listener) }()
	var finished chan error
	if work != nil {
		finished = make(chan error, 1)
		go func() { finished <- work(ctx) }()
	}
	var installErr error
	for {
		select {
		case installErr = <-finished:
			finished = nil
			if installErr != nil {
				status := handler.snapshot()
				status.Phase = "failed"
				status.Error = installErr.Error()
				handler.set(status)
			}
			// Retain failure for polling until shutdown, and return the original
			// error to main then. A successful reboot normally stops us shortly.
		case <-ctx.Done():
			closeErr := server.Close()
			serveErr := <-served
			if errors.Is(serveErr, http.ErrServerClosed) {
				serveErr = nil
			}
			if finished != nil {
				installErr = <-finished
			}
			return errors.Join(installErr, closeErr, serveErr)
		case err := <-served:
			cancel()
			closeErr := server.Close()
			if finished != nil {
				installErr = <-finished
			}
			return errors.Join(installErr, closeErr, fmt.Errorf("serve DPU firmware status: %w", err))
		}
	}
}

func installedOSStatus(target, marker string, checkRoot func(string) error) (installermedia.Status, error) {
	if err := checkRoot(target); err != nil {
		return installermedia.Status{}, err
	}
	raw, err := os.ReadFile(marker) // #nosec G304 -- The boot service supplies the fixed installed-OS marker path; it is not taken from a status request.
	if err != nil {
		return installermedia.Status{}, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "installed OS identity cannot be read", Cause: err}
	}
	status := installermedia.Status{RequestID: strings.TrimSuffix(string(raw), "\n"), Phase: "booted"}
	if err := status.Validate(); err != nil {
		return installermedia.Status{}, err
	}
	return status, nil
}

func rootOnDisk(target string) (result error) {
	defer func() {
		if result != nil {
			result = &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "installed OS root cannot be confirmed", Cause: result}
		}
	}()
	var root unix.Stat_t
	if err := unix.Stat("/", &root); err != nil {
		return fmt.Errorf("inspect running root filesystem: %w", err)
	}
	rootDevice, err := filepath.EvalSymlinks(fmt.Sprintf("/sys/dev/block/%d:%d", unix.Major(root.Dev), unix.Minor(root.Dev)))
	if err != nil {
		return fmt.Errorf("resolve running root block device: %w", err)
	}
	targetDevice, err := filepath.EvalSymlinks("/sys/class/block/" + filepath.Base(target))
	if err != nil {
		return fmt.Errorf("resolve installed OS disk: %w", err)
	}
	if rootDevice != targetDevice && !strings.HasPrefix(rootDevice, targetDevice+"/") {
		return errors.New("running root filesystem is not on the installed OS disk")
	}
	return nil
}
