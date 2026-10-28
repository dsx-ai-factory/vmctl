// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
)

var (
	ErrAccess       = errors.New("invalid register access")
	ErrFull         = errors.New("FIFO is full")
	ErrEmpty        = errors.New("FIFO is empty")
	ErrStale        = errors.New("DPU session is stale")
	ErrUnsupported  = errors.New("operation is not implemented")
	ErrResetPending = errors.New("DPU reset is pending")
)

// ResetRequest is an asynchronous request, not evidence that the DPU reset.
// The lifecycle owner must execute it and call CompleteReset with its result.
type ResetRequest struct {
	Session  uint64
	BootMode uint8
}

// Board is shared by a PCI frontend and a transport/boot endpoint. Calls never
// wait for guest IO. The mutex only protects bounded register/FIFO operations.
// No operation reports a boot, installation, or shutdown that was not observed.
type Board struct {
	mu             sync.Mutex
	owner          string
	boot, htt, tth wordFIFO
	bootOrder      bootQueue
	sp             [4]uint64
	bootMode       uint64
	semaphore      uint64
	session        uint64
	resetCapable   bool
	reset          *ResetRequest
	resetTaken     bool
	resetError     error
	logWords       [127]uint64
	logIndex       int
	started        time.Time
	bootChanged    chan struct{}
}

func New(owner string) *Board {
	return &Board{owner: owner, boot: newFIFO(BootWords), htt: newFIFO(TMWords),
		tth: newFIFO(TMWords), bootMode: 1, session: 1, started: time.Now(), sp: [4]uint64{0, 1 << 4}, bootChanged: make(chan struct{}, 1)}
}

// BootChanged wakes the sole boot consumer. It is an edge notification; always
// drain and recheck state before waiting. PCI callbacks never wait for a worker.
func (b *Board) BootChanged() <-chan struct{} { return b.bootChanged }
func (b *Board) notifyBoot() {
	select {
	case b.bootChanged <- struct{}{}:
	default:
	}
}

func (b *Board) fail(operation string, offset uint64, cause error) error {
	code := diagnostic.CodeUnavailable
	if errors.Is(cause, ErrAccess) {
		code = diagnostic.CodeInvalidInput
	}
	if errors.Is(cause, ErrStale) {
		code = diagnostic.CodeConflict
	}
	return &diagnostic.Error{Code: code, Summary: "RShim operation failed", Fields: []diagnostic.Field{
		{Label: "attachment", Value: b.owner}, {Label: "operation", Value: operation},
		{Label: "register", Value: fmt.Sprintf("0x%x", offset)},
	}, Cause: cause}
}

func (b *Board) badAccess(operation string, offset uint64, size uint32) error {
	return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "RShim register access is invalid", Fields: []diagnostic.Field{
		{Label: "attachment", Value: b.owner}, {Label: "operation", Value: operation},
		{Label: "register", Value: fmt.Sprintf("0x%x", offset)},
		{Label: "access bytes", Value: fmt.Sprint(size)},
		{Label: "expected access", Value: "aligned 4 or 8 bytes within the 8 MiB BAR; side effects and controls require 8 bytes"},
	}, Cause: ErrAccess}
}

// Session identifies one DPU stream lifetime. Reset invalidates retained words
// and callbacks from the previous lifetime. PCI function reset is not DPU reset.
func (b *Board) Session() uint64 { b.mu.Lock(); defer b.mu.Unlock(); return b.session }

// EnableReset is called only after a lifecycle consumer is installed.
func (b *Board) EnableReset() { b.mu.Lock(); defer b.mu.Unlock(); b.resetCapable = true }

func access(offset uint64, size uint32) bool {
	return (size == 4 || size == 8) && offset < BARSize && offset%uint64(size) == 0
}

func scratchIndex(offset uint64) int {
	switch offset {
	case Scratchpad1:
		return 0
	case Scratchpad2:
		return 1
	case Scratchpad3:
		return 2
	case Scratchpad6:
		return 3
	default:
		return -1
	}
}

// Read accepts aligned dword/qword accesses to ordinary registers. Registers
// with read side effects require a qword; a partial read must not consume data.
func (b *Board) Read(offset uint64, size uint32) (uint64, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !access(offset, size) {
		return 0, b.badAccess("read", offset, size)
	}
	if offset >= OPN && offset < OPN+16 {
		if size != 4 {
			return 0, b.fail("read OPN", offset, ErrAccess)
		}
		// No physical manufacturing part number is assigned. The daemon
		// renders an empty OPN as N/A rather than inventing hardware identity.
		return 0, nil
	}
	base := offset &^ 7
	var value uint64
	if i := scratchIndex(base); i >= 0 {
		value = b.sp[i]
	} else {
		switch base {
		case FabricDimension:
			value = 1 // Nonzero presence value used by rshim_access_check.
		case BootControl:
			value = b.bootMode
		case WatchdogControl:
			value = 0 // Disabled until watchdog enable/countdown is implemented.
		case Uptime:
			// BF3: 200 MHz.
			value = uint64(time.Since(b.started).Nanoseconds()) / 5 // #nosec G115 -- New records the monotonic start time; elapsed nanoseconds are nonnegative.
		case ResetControl:
			if b.resetError != nil {
				return 0, b.fail("read reset result", offset, b.resetError)
			}
			if b.reset != nil {
				value = ResetPending
			}
		case BootFIFOCount:
			value = uint64(b.boot.count) // #nosec G115 -- FIFO operations preserve a count between zero and the fixed capacity.
		case HostToTileStatus:
			value = uint64(b.htt.count) // #nosec G115 -- FIFO operations preserve a count between zero and the fixed capacity.
		case TileToHostStatus:
			value = uint64(b.tth.count) // #nosec G115 -- FIFO operations preserve a count between zero and the fixed capacity.
		case ScratchBufferControl:
			value = uint64(b.logIndex) // #nosec G115 -- Log writes, reads and seeks preserve an index between zero and 127.
		case Semaphore0:
			if size != 8 {
				return 0, b.fail("acquire log semaphore", offset, ErrAccess)
			}
			value, b.semaphore = b.semaphore, 1
		case ScratchBufferData:
			if size != 8 {
				return 0, b.fail("read log", offset, ErrAccess)
			}
			if b.logIndex == len(b.logWords) {
				return 0, b.fail("read log", offset, ErrEmpty)
			}
			value = b.logWords[b.logIndex]
			b.logIndex++
		case TileToHostData:
			if size != 8 {
				return 0, b.fail("read TMFIFO", offset, ErrAccess)
			}
			if b.tth.count == 0 {
				return 0, b.fail("read TMFIFO", offset, ErrEmpty)
			}
			value = b.tth.pop()
		default:
			return 0, b.fail("read", offset, ErrUnsupported)
		}
	}
	if size == 4 {
		return (value >> ((offset & 7) * 8)) & 0xffffffff, nil
	}
	return value, nil
}

func (b *Board) Write(offset, value uint64, size uint32) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !access(offset, size) {
		return b.badAccess("write", offset, size)
	}
	base := offset &^ 7
	if i := scratchIndex(base); i >= 0 {
		if size == 4 {
			shift := (offset & 7) * 8
			b.sp[i] = (b.sp[i] &^ (uint64(0xffffffff) << shift)) | ((value & 0xffffffff) << shift)
		} else {
			b.sp[i] = value
		}
		return nil
	}
	// Controls and data ports are deliberately atomic at this boundary.
	if size != 8 {
		return b.badAccess("write", offset, size)
	}
	switch offset {
	case SoftwareInterrupt:
		// The released installer's clear_sp2_267 sends SWINT2 after clearing
		// runtime-upgrade, activation and reset-inhibit requests. Our managed
		// boot consumer already operates in that normal mode, so this is an
		// idempotent preparation notification. No guest interrupt or firmware
		// completion is invented. Deferred upgrade and other SWINT commands
		// require a DPU firmware consumer and remain explicitly unsupported.
		if value != 4 || b.sp[1]&196 != 0 {
			return b.fail("notify unsupported firmware operation", offset, ErrUnsupported)
		}
	case WatchdogControl:
		if value != 0 {
			return b.fail("enable watchdog", offset, ErrUnsupported)
		}
	case BootControl:
		if value > 3 {
			return b.fail("select boot mode", offset, ErrAccess)
		}
		b.bootMode = value
		b.notifyBoot()
	case ResetControl:
		if value != ResetKey {
			return b.fail("request reset", offset, ErrAccess)
		}
		if !b.resetCapable {
			return b.fail("request reset without lifecycle consumer", offset, ErrUnsupported)
		}
		if b.reset != nil {
			return b.fail("request reset", offset, ErrResetPending)
		}
		b.session++
		b.boot.reset()
		b.bootOrder.reset()
		b.htt.reset()
		b.tth.reset()
		b.resetError = nil
		b.reset = &ResetRequest{Session: b.session, BootMode: uint8(b.bootMode)} // #nosec G115 -- BootControl accepts only modes zero through three; New initializes mode one.
		b.resetTaken = false
		b.notifyBoot()
	case BootFIFOData, HostToTileData:
		if b.reset != nil {
			return b.fail("write FIFO", offset, ErrResetPending)
		}
		if b.resetError != nil {
			return b.fail("write FIFO after failed reset", offset, b.resetError)
		}
		q := &b.htt
		if offset == BootFIFOData {
			q = &b.boot
		}
		if q.count == len(q.words) {
			return b.fail("write FIFO", offset, ErrFull)
		}
		q.push(value)
		if offset == BootFIFOData {
			b.bootOrder.push(nil)
			b.notifyBoot()
		}
	case Semaphore0:
		if value != 0 {
			return b.fail("release log semaphore", offset, ErrAccess)
		}
		b.semaphore = 0
	case ScratchBufferControl:
		if value > uint64(len(b.logWords)) {
			return b.fail("seek log", offset, ErrAccess)
		}
		b.logIndex = int(value)
	default:
		return b.fail("write", offset, ErrUnsupported)
	}
	return nil
}

// TakeReset returns a request once; a missing request is ordinary idle state.
func (b *Board) TakeReset() (ResetRequest, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.reset == nil || b.resetTaken {
		return ResetRequest{}, false
	}
	b.resetTaken = true
	return *b.reset, true
}

func (b *Board) CompleteReset(session uint64, result error) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.reset == nil || !b.resetTaken || session != b.session {
		return b.fail("complete reset", ResetControl, ErrStale)
	}
	b.reset, b.resetError = nil, result
	if result != nil {
		return b.fail("complete reset", ResetControl, result)
	}
	return nil
}

// Disconnect invalidates streams without claiming that the DPU powered off.
func (b *Board) Disconnect() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.session++
	b.boot.reset()
	b.bootOrder.reset()
	b.htt.reset()
	b.tth.reset()
	b.reset, b.resetError = nil, nil
	b.notifyBoot()
}

func (b *Board) checkSession(session, offset uint64) error {
	if session != b.session {
		return b.fail("transfer FIFO", offset, ErrStale)
	}
	if b.reset != nil {
		return b.fail("transfer FIFO", offset, ErrResetPending)
	}
	if b.resetError != nil {
		return b.fail("transfer FIFO after failed reset", offset, b.resetError)
	}
	return nil
}

// ReceiveBoot and ReceiveHost consume only what their caller can accept. Empty
// reads return zero, nil. A transport must not call these until it owns delivery.
func (b *Board) ReceiveBoot(session uint64, words []uint64) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.checkSession(session, BootFIFOData); err != nil {
		return 0, err
	}
	return b.bootOrder.drainWords(&b.boot, words), nil
}
func (b *Board) ReceiveHost(session uint64, words []uint64) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.checkSession(session, HostToTileData); err != nil {
		return 0, err
	}
	return b.htt.drain(words), nil
}

// SendDPU reports the accepted prefix. A full FIFO returns ErrFull without
// overwriting unread data; callers retain and retry the remaining suffix.
func (b *Board) SendDPU(session uint64, words []uint64) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.checkSession(session, TileToHostData); err != nil {
		return 0, err
	}
	n := min(len(words), len(b.tth.words)-b.tth.count)
	for _, word := range words[:n] {
		b.tth.push(word)
	}
	if n != len(words) {
		return n, b.fail("send DPU TMFIFO", TileToHostData, ErrFull)
	}
	return n, nil
}
