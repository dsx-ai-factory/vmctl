// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package qemu

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"path/filepath"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/pkg/device"
)

func LifecycleSocket(qmp string) string { return filepath.Join(filepath.Dir(qmp), "lifecycle.sock") }

type LifecycleObservation struct {
	Key   string
	Kind  device.LifecycleKind
	Power device.MachinePowerState
}

// WatchLifecycle uses the dedicated monitor created for authorized observers.
// It keeps RESET separate from STOP/RESUME and never infers shutdown from EOF.
func WatchLifecycle(ctx context.Context, socket string, ready func(device.MachinePowerState) error, emit func(LifecycleObservation) error) (returnErr error) {
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", socket)
	if err != nil {
		return lifecycleObservationError(err)
	}
	defer func() {
		if err := conn.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			returnErr = errors.Join(returnErr, lifecycleObservationError(err))
		}
	}()
	closed := make(chan error, 1)
	stop := context.AfterFunc(ctx, func() { closed <- conn.Close() })
	defer func() {
		if !stop() {
			if err := <-closed; err != nil && !errors.Is(err, net.ErrClosed) {
				returnErr = errors.Join(returnErr, err)
			}
		}
	}()
	decoder, encoder := json.NewDecoder(conn), json.NewEncoder(conn)
	var hello map[string]json.RawMessage
	if err := decoder.Decode(&hello); err != nil {
		return lifecycleObservationError(err)
	}
	if _, ok := hello["QMP"]; !ok {
		return lifecycleObservationError(errors.New("missing QMP greeting"))
	}
	shutdown := false
	power := device.MachinePowerOn
	handle := func(frame map[string]json.RawMessage) error {
		var name string
		if err := json.Unmarshal(frame["event"], &name); err != nil {
			return lifecycleObservationError(err)
		}
		var event LifecycleObservation
		switch name {
		case "RESET":
			event.Kind, event.Power = device.LifecycleReset, power
		case "SHUTDOWN":
			event.Kind, event.Power = device.LifecycleStopped, device.MachinePowerOff
			shutdown = true
		case "STOP":
			event.Kind, event.Power = device.LifecyclePaused, device.MachinePowerPaused
		case "RESUME":
			event.Kind, event.Power = device.LifecycleResumed, device.MachinePowerOn
		default:
			return nil
		}
		var stamp struct {
			Seconds      int64 `json:"seconds"`
			Microseconds int64 `json:"microseconds"`
		}
		if err := json.Unmarshal(frame["timestamp"], &stamp); err != nil {
			return lifecycleObservationError(err)
		}
		if stamp.Seconds <= 0 || stamp.Microseconds < 0 || stamp.Microseconds >= 1000000 {
			return lifecycleObservationError(errors.New("invalid QMP event timestamp"))
		}
		event.Key = fmt.Sprintf("%s/%d/%d", name, stamp.Seconds, stamp.Microseconds)
		power = event.Power
		return emit(event)
	}
	command := func(name string) (json.RawMessage, error) {
		if err := encoder.Encode(map[string]string{"execute": name}); err != nil {
			return nil, lifecycleObservationError(err)
		}
		for {
			var frame map[string]json.RawMessage
			if err := decoder.Decode(&frame); err != nil {
				return nil, lifecycleObservationError(err)
			}
			if _, ok := frame["event"]; ok {
				if err := handle(frame); err != nil {
					return nil, err
				}
				continue
			}
			if raw, ok := frame["return"]; ok {
				return raw, nil
			}
			return nil, lifecycleObservationError(errors.New("QMP lifecycle query was rejected"))
		}
	}
	if _, err := command("qmp_capabilities"); err != nil {
		return err
	}
	status, err := command("query-status")
	if err != nil {
		return err
	}
	var state struct {
		Status string `json:"status"`
	}
	if err := json.Unmarshal(status, &state); err != nil {
		return lifecycleObservationError(err)
	}
	power = device.MachinePowerOn
	switch state.Status {
	case "running":
	case "paused", "prelaunch":
		power = device.MachinePowerPaused
	case "shutdown":
		power = device.MachinePowerOff
	default:
		return lifecycleObservationError(fmt.Errorf("unsupported QMP run state %q", state.Status))
	}
	if err := ready(power); err != nil {
		return err
	}
	for {
		var frame map[string]json.RawMessage
		if err := decoder.Decode(&frame); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if errors.Is(err, io.EOF) && shutdown {
				return nil
			}
			return lifecycleObservationError(err)
		}
		if _, ok := frame["event"]; !ok {
			return lifecycleObservationError(errors.New("unexpected QMP lifecycle response"))
		}
		if err := handle(frame); err != nil {
			return err
		}
	}
}
func lifecycleObservationError(cause error) error {
	return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "machine lifecycle observation failed", Cause: cause}
}
