// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package endpoint

import (
	"context"
	"errors"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/nvidia-dev/vmctl/devices/rshim/model"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/pkg/device"
)

type controlledChip struct {
	mu       sync.Mutex
	state    device.ChipState
	stateErr error
	resets   int
	peers    chan net.Conn
}

func (c *controlledChip) EnsureOn(context.Context) error { return errors.New("unexpected ensure on") }
func (c *controlledChip) Reset(context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.resets++
	c.state.Generation = "second"
	return nil
}
func (c *controlledChip) State(context.Context) (device.ChipState, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.state, c.stateErr
}
func (c *controlledChip) Console(ctx context.Context) (io.ReadWriteCloser, error) {
	serial, guest := net.Pipe()
	select {
	case c.peers <- guest:
		return serial, nil
	case <-ctx.Done():
		return nil, errors.Join(ctx.Err(), serial.Close(), guest.Close())
	}
}
func waitConsole(t *testing.T, c *controlledChip) net.Conn {
	t.Helper()
	select {
	case conn := <-c.peers:
		return conn
	case <-time.After(3 * time.Second):
		t.Fatal("console did not connect")
		return nil
	}
}

func TestControllerRecreatesConsoleOnResetAndLogsObservedPowerOff(t *testing.T) {
	board := model.New("test")
	chip := &controlledChip{state: device.ChipState{Power: "on", Generation: "first"}, peers: make(chan net.Conn, 2)}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- (Transport{Board: board}).Control(ctx, chip) }()
	defer func() {
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Error(err)
		}
	}()
	first := waitConsole(t, chip)
	defer func() {
		if err := first.Close(); err != nil {
			t.Error(err)
		}
	}()
	if count, err := board.Read(model.ScratchBufferControl, 8); err != nil || count != 0 {
		t.Fatalf("invented power-off log count=%d error=%v", count, err)
	}
	session := board.Session()
	if err := board.Write(model.ResetControl, model.ResetKey, 8); err != nil {
		t.Fatal(err)
	}
	second := waitConsole(t, chip)
	defer func() {
		if err := second.Close(); err != nil {
			t.Error(err)
		}
	}()
	chip.mu.Lock()
	resets := chip.resets
	chip.mu.Unlock()
	if resets != 1 || board.Session() <= session {
		t.Fatalf("reset count=%d session=%d", resets, board.Session())
	}
	if _, err := first.Read(make([]byte, 1)); err != io.EOF {
		t.Fatalf("old console remained active: %v", err)
	}
	chip.mu.Lock()
	chip.state = device.ChipState{Power: "off"}
	chip.mu.Unlock()
	deadline := time.Now().Add(3 * time.Second)
	for {
		count, err := board.Read(model.ScratchBufferControl, 8)
		if err != nil {
			t.Fatal(err)
		}
		if count > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("observed power off was not logged")
		}
		time.Sleep(time.Millisecond)
	}
	if _, err := second.Read(make([]byte, 1)); err != io.EOF {
		t.Fatalf("powered-off console remained active: %v", err)
	}
}

func TestControllerDoesNotInferPowerOffFromObservationFailure(t *testing.T) {
	board := model.New("test")
	cause := errors.New("runtime unavailable")
	chip := &controlledChip{stateErr: cause}
	err := (Transport{Board: board}).Control(t.Context(), chip)
	if !errors.Is(err, cause) {
		t.Fatal(err)
	}
	count, err := board.Read(model.ScratchBufferControl, 8)
	if err != nil || count != 0 {
		t.Fatalf("false System Off observation: count=%d error=%v", count, err)
	}
}

func TestControllerRetriesUnavailableObservationWithoutFalsePowerOff(t *testing.T) {
	board := model.New("test")
	cause := errors.New("monitor disappeared during shutdown")
	chip := &controlledChip{stateErr: &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "state observation failed", Cause: cause}}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	warned := make(chan error, 1)
	go func() { done <- (Transport{Board: board, Warn: func(err error) { warned <- err }}).Control(ctx, chip) }()
	defer func() {
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Error(err)
		}
	}()
	select {
	case err := <-warned:
		if !errors.Is(err, cause) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("missing observation warning")
	}
	if count, err := board.Read(model.ScratchBufferControl, 8); err != nil || count != 0 {
		t.Fatalf("unavailable query became power off: %d %v", count, err)
	}
	chip.mu.Lock()
	chip.stateErr = nil
	chip.state = device.ChipState{Power: "off"}
	chip.mu.Unlock()
	deadline := time.Now().Add(2 * time.Second)
	for {
		count, err := board.Read(model.ScratchBufferControl, 8)
		if err != nil {
			t.Fatal(err)
		}
		if count > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("observation never recovered")
		}
		time.Sleep(time.Millisecond)
	}
}
