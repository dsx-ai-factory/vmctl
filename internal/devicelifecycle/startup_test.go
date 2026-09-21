// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package devicelifecycle

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"path/filepath"
	"sync"
	"testing"
	"time"

	toolqemu "github.com/nvidia-dev/vmctl/internal/clients/qemu"
	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/internal/invocation"
	"github.com/nvidia-dev/vmctl/internal/state"
	"github.com/nvidia-dev/vmctl/internal/vmdconfig"
)

type scanRegistry struct {
	once    sync.Once
	scanned chan struct{}
}

func (r *scanRegistry) Directories() ([]string, error) {
	r.once.Do(func() { close(r.scanned) })
	return nil, nil
}

func TestPreparedObservationSurvivesRunnerStartup(t *testing.T) {
	store := state.MustNew(t.TempDir())
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := store.Add(t.Context(), domain.Machine{ID: "host", Name: "host", State: domain.MachineStopped}); err != nil {
		t.Fatal(err)
	}
	qmp := filepath.Join(t.TempDir(), "qmp.sock")
	listener, err := net.Listen("unix", toolqemu.LifecycleSocket(qmp))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := listener.Close(); err != nil {
			t.Error(err)
		}
	}()
	served := make(chan error, 1)
	go func() {
		served <- func() (returnErr error) {
			conn, err := listener.Accept()
			if err != nil {
				return err
			}
			defer func() { returnErr = errors.Join(returnErr, conn.Close()) }()
			enc, dec := json.NewEncoder(conn), json.NewDecoder(conn)
			if err := enc.Encode(map[string]any{"QMP": map[string]any{}}); err != nil {
				return err
			}
			for range 2 {
				var req map[string]string
				if err := dec.Decode(&req); err != nil {
					return err
				}
				if err := enc.Encode(map[string]any{"return": map[string]string{"status": "prelaunch"}}); err != nil {
					return err
				}
			}
			var req any
			if err := dec.Decode(&req); !errors.Is(err, io.EOF) {
				return err
			}
			return nil
		}()
	}()
	registry := &scanRegistry{scanned: make(chan struct{})}
	s := &Service{Registry: registry, Open: func(string, vmdconfig.VMDConfig) (*state.Store, func() error, error) {
		return store, func() error { return nil }, nil
	}, Ensure: func(context.Context, *state.Store, string, func(context.Context) error, vmdconfig.VMDConfig) error {
		return nil
	}}
	ctx, cancel := context.WithCancel(t.Context())
	defer func() { cancel(); s.wg.Wait() }()
	if err := s.Prepare(ctx); err != nil {
		t.Fatal(err)
	}
	requestCtx, requestCancel := context.WithTimeout(invocation.WithProcessState(ctx, store.Dir(), nil), 5*time.Second)
	defer requestCancel()
	request := toolqemu.StartRequest{ID: "host"}
	runtime := toolqemu.Runtime{Generation: "generation", QMPPath: qmp}
	if err := s.BeforeStart(requestCtx, request, runtime); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx) }()
	select {
	case <-registry.scanned:
	case <-requestCtx.Done():
		t.Fatal(requestCtx.Err())
	}
	// Starting the discovery runner must retain the already established monitor.
	if err := s.BeforeStart(requestCtx, request, runtime); err != nil {
		t.Fatal(err)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := <-served; err != nil {
		t.Fatal(err)
	}
}
