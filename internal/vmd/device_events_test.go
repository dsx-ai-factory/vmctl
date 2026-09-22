// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package vmd

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"path/filepath"
	"testing"
	"time"

	toolqemu "github.com/nvidia-dev/vmctl/internal/clients/qemu"
	"github.com/nvidia-dev/vmctl/internal/invocation"
	"github.com/nvidia-dev/vmctl/pkg/device"
)

func TestDaemonDeliversOnlySystemResetFromQMP(t *testing.T) {
	qmp := filepath.Join(t.TempDir(), "qmp.sock")
	listener, err := net.Listen("unix", toolqemu.LifecycleSocket(qmp))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	defer func() {
		if err := listener.Close(); err != nil {
			t.Error(err)
		}
	}()
	frames := make(chan string)
	served := make(chan error, 1)
	go func() {
		served <- func() (result error) {
			conn, err := listener.Accept()
			if err != nil {
				return err
			}
			defer func() { result = errors.Join(result, conn.Close()) }()
			encoder, decoder := json.NewEncoder(conn), json.NewDecoder(conn)
			if err := encoder.Encode(map[string]any{"QMP": map[string]any{}}); err != nil {
				return err
			}
			for range 2 {
				var req map[string]string
				if err := decoder.Decode(&req); err != nil {
					return err
				}
				if err := encoder.Encode(map[string]any{"return": map[string]string{"status": "prelaunch"}}); err != nil {
					return err
				}
			}
			for {
				select {
				case <-ctx.Done():
					return nil
				case name := <-frames:
					if err := encoder.Encode(map[string]any{"event": name}); err != nil {
						return err
					}
				}
			}
		}()
	}()
	server := &Server{}
	server.devices.start(ctx)
	defer func() {
		cancel()
		server.devices.close()
		if err := <-served; err != nil {
			t.Error(err)
		}
	}()
	requestCtx, end := context.WithTimeout(invocation.WithProcessState(ctx, "/catalog", nil), time.Second)
	defer end()
	if err := server.ObserveDeviceHost(requestCtx, toolqemu.StartRequest{ID: "host"}, toolqemu.Runtime{Generation: "generation", QMPPath: qmp}); err != nil {
		t.Fatal(err)
	}
	server.devices.mu.Lock()
	w := server.devices.watches["/catalog\x00host"]
	server.devices.mu.Unlock()
	if w == nil {
		t.Fatal("observer missing")
	}
	sub, release := server.devices.subscribe(ctx, w)
	defer release()
	if event := <-sub.events; event != device.HostPowerOn {
		t.Fatal(event)
	}
	for _, name := range []string{"STOP", "RESUME", "NIC_RX_FILTER_CHANGED", "RESET"} {
		select {
		case frames <- name:
		case <-time.After(time.Second):
			t.Fatal("QMP blocked")
		}
	}
	select {
	case event := <-sub.events:
		if event != device.HostReset {
			t.Fatalf("not a reset: %s", event)
		}
	case <-time.After(time.Second):
		t.Fatal("RESET was not delivered")
	}
	select {
	case event := <-sub.events:
		t.Fatalf("extra host event: %s", event)
	default:
	}
}

func TestSlowDeviceCannotBlockQMP(t *testing.T) {
	server := &Server{}
	server.devices.start(t.Context())
	defer server.devices.close()
	w := &deviceWatch{subscribers: make(map[*deviceSubscription]struct{})}
	sub, release := server.devices.subscribe(t.Context(), w)
	defer release()
	for range 33 {
		server.devices.publish(w, device.HostReset)
	}
	select {
	case <-sub.ctx.Done():
		if err := context.Cause(sub.ctx); err == nil || err.Error() != "device host event queue is full" {
			t.Fatal(err)
		}
	default:
		t.Fatal("overflow silently dropped host events")
	}
}
