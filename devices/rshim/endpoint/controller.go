// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package endpoint

import (
	"context"
	"errors"
	"time"

	"github.com/nvidia-dev/vmctl/devices/rshim/model"
	"github.com/nvidia-dev/vmctl/devices/rshim/tmfifo"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/pkg/device"
)

func (t Transport) Control(ctx context.Context, chip device.ChipControl) (returnErr error) {
	t.Board.EnableReset()
	var stop context.CancelFunc
	var ended <-chan error
	var stopBoot context.CancelFunc
	var bootEnded <-chan error
	closeBoot := func() error {
		if stopBoot == nil {
			return nil
		}
		stopBoot()
		err := <-bootEnded
		stopBoot, bootEnded = nil, nil
		if errors.Is(err, context.Canceled) || errors.Is(err, model.ErrStale) || errors.Is(err, model.ErrResetPending) {
			return nil
		}
		return err
	}
	closeSession := func() error {
		if stop == nil {
			return nil
		}
		stop()
		err := <-ended
		stop, ended = nil, nil
		if errors.Is(err, context.Canceled) || errors.Is(err, model.ErrStale) || errors.Is(err, model.ErrResetPending) {
			return nil
		}
		return err
	}
	defer func() { returnErr = errors.Join(returnErr, closeSession(), closeBoot()) }()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	nextObservation := time.Time{}
	var previous device.ChipState
	warned := false
	stateWarned := false
	pendingLog := ""
	installerLogs := false
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if reset, ok := t.Board.TakeReset(); ok {
			installerLogs = false
			if err := closeBoot(); err != nil {
				t.warn(err)
			}
			if err := closeSession(); err != nil {
				t.warn(err)
			}
			var err error
			bootChip, canBoot := chip.(device.ChipBootController)
			switch reset.BootMode {
			case 0:
				if !canBoot || t.FS == nil {
					err = failure("RShim boot-stream reset requires managed boot and storage", model.ErrUnsupported)
				} else {
					err = bootChip.PowerOff(ctx)
				}
			case 1:
				err = chip.Reset(ctx)
			default:
				err = failure("RShim boot-swap reset is unsupported", model.ErrUnsupported)
			}
			if err := t.Board.CompleteReset(reset.Session, err); err != nil {
				return err
			}
			if reset.BootMode == 0 {
				bootCtx, cancel := context.WithCancel(ctx)
				result := make(chan error, 1)
				stopBoot, bootEnded = cancel, result
				go func() { result <- t.boot(bootCtx, bootChip, reset.Session) }()
			}
			if t.Network != nil {
				t.Network.Reset()
			}
			previous = device.ChipState{}
			nextObservation = time.Time{}
		}
		// Upload owns the target lifecycle claim. Keep the supervisor available
		// for cancellation/reset instead of waiting behind that claim in State.
		if bootEnded == nil && time.Now().After(nextObservation) {
			state, err := chip.State(ctx)
			nextObservation = time.Now().Add(500 * time.Millisecond)
			if err != nil {
				if d := diagnostic.Primary(err); d != nil && d.Code == diagnostic.CodeUnavailable && ctx.Err() == nil {
					if !stateWarned {
						t.warn(err)
						stateWarned = true
					}
					continue // A disappearing monitor is not an observation of power off.
				}
				return err
			}
			stateWarned = false
			if state.Generation != previous.Generation || state.Power == "off" {
				if err := closeSession(); err != nil {
					t.warn(err)
				}
				if state != previous {
					t.Board.Disconnect()
					if t.Network != nil {
						t.Network.Reset()
					}
				}
			}
			if state.Power == "off" && previous.Power != "off" {
				pendingLog = "System Off"
			}
			previous = state
			if stop == nil && (state.Power == "on" || state.Power == "paused") {
				sessionCtx, cancel := context.WithCancel(ctx)
				console, err := chip.Console(sessionCtx)
				if err != nil {
					cancel()
					if d := diagnostic.Primary(err); d != nil && (d.Code == diagnostic.CodePermission || d.Code == diagnostic.CodeInvalidInput) {
						return err
					}
					if !warned {
						t.warn(err)
						warned = true
					}
				} else {
					result := make(chan error, 1)
					stop, ended = cancel, result
					session := t.Board.Session()
					logs := installerLogs
					go func() { result <- t.run(sessionCtx, console, session, logs) }()
					warned = false
				}
			}
		}
		if pendingLog != "" {
			err := t.Board.AppendLog(t.Board.Session(), pendingLog)
			if err == nil {
				pendingLog = ""
			} else if !errors.Is(err, model.ErrFull) {
				return err
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-bootEnded:
			stopBoot()
			stopBoot, bootEnded = nil, nil
			if err != nil && !errors.Is(err, model.ErrStale) && !errors.Is(err, model.ErrResetPending) {
				if d := diagnostic.Primary(err); d == nil || d.Code != diagnostic.CodeInvalidInput {
					return err
				}
				// A rejected image must not destroy the register interface needed
				// to retry the next boot. No installation success is reported.
				t.warn(err)
				pendingLog = "Boot failed: invalid BFB"
				nextObservation = time.Now().Add(500 * time.Millisecond)
			} else {
				installerLogs = err == nil
				nextObservation = time.Time{}
			}
		case err := <-ended:
			stop()
			stop, ended = nil, nil
			// A reset invalidates old workers before the supervisor takes the request.
			if !errors.Is(err, model.ErrStale) && !errors.Is(err, model.ErrResetPending) {
				if errors.Is(err, tmfifo.ErrFrame) || errors.Is(err, model.ErrUnsupported) {
					return err
				}
				t.warn(err)
				t.Board.Disconnect()
			}
		case <-tick.C:
		}
	}
}
