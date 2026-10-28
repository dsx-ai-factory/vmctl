// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package frontend translates register failures at the native MMIO boundary.
package frontend

import (
	"github.com/nvidia-dev/vmctl/devices/rshim/model"
	"github.com/nvidia-dev/vmctl/pkg/device"
	"sync"
)

// Frontend adapts register access to the native MMIO ABI, which has no error
// return. It latches the first diagnostic, notifies event dispatch (which
// reports it once), and makes subsequent reads return the hardware all-ones
// unavailable value. The attachment must be recreated after
// a terminal protocol fault. No FIFO is drained without a consumer.
type Frontend struct {
	mu       sync.Mutex
	board    *model.Board
	notifier device.Notifier
	fault    error
	reported bool
	memory   device.Memory
	dma      dmaState
}

func (f *Frontend) fail(err error) {
	if f.fault == nil {
		f.fault = err
		if f.notifier != nil {
			f.notifier.Notify()
		}
	}
}
func (f *Frontend) Read(offset uint64, size uint32) uint64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fault == nil {
		if dmaRegister(offset) {
			value, err := f.readDMA(offset, size)
			if err != nil {
				warnDMA(err)
			}
			return value
		}
		value, err := f.board.Read(offset, size)
		if err == nil {
			return value
		}
		f.fail(err)
	}
	if size == 4 {
		return 0xffffffff
	}
	return ^uint64(0)
}
func (f *Frontend) Write(offset, value uint64, size uint32) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fault != nil {
		return
	}
	if dmaRegister(offset) {
		if err := f.writeDMA(offset, value, size); err != nil {
			warnDMA(err)
		}
		return
	}
	if err := f.board.Write(offset, value, size); err != nil {
		f.fail(err)
	}
}
func (f *Frontend) Events() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.reported {
		return nil
	}
	if f.fault != nil {
		f.reported = true
		return f.fault
	}
	return nil
}

func New(board *model.Board) *Frontend { return &Frontend{board: board} }

// SetNotifier is called during setup before runtime MMIO dispatch.
func (f *Frontend) SetNotifier(n device.Notifier) { f.notifier = n }

// Fail forwards a terminal worker diagnostic to the single native event boundary.
func (f *Frontend) Fail(err error) { f.mu.Lock(); defer f.mu.Unlock(); f.fail(err) }
