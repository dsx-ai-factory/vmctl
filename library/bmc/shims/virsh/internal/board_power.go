// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package virsh

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"
	"unsafe"

	"github.com/NVIDIA/vmctl/internal/diagnostic"
	"golang.org/x/sys/unix"
)

// Commands of the vmctl-library board power controller's BAR0 register
// (devices/board_power_controller). The register reads back 0 for unknown,
// 1 off, 2 on, 3 busy, 4 failed and 6 when the reset dependencies are ready.
const (
	boardCycle        uint32 = 5
	boardPrepareReset uint32 = 6

	boardStatusOn   uint32 = 2
	boardStatusBusy uint32 = 3
)

// The BMC launcher bind-mounts the controller's BAR0 resource at
// boardRegisterPath when the BMC guest has the device. The lock serializes a
// board transaction across shim invocations. Both are variables for tests.
var (
	boardLockPath     = "/var/lib/vm-bmc-virsh/board-power.lock"
	boardRegisterPath = "/run/vm-board-power"
	boardTimeout      = 3 * time.Minute
	boardPollInterval = 50 * time.Millisecond
)

// boardFlock takes the transaction lock. A variable for tests.
var boardFlock = unix.Flock

// boardCommandRunner submits one board command. A variable for tests.
var boardCommandRunner = runBoardCommand

// boardRegister is the controller's 32-bit command and status register. A
// store submits a command; a load returns the device's status, not the value
// stored.
type boardRegister interface {
	load() uint32
	store(uint32)
}

type mappedBoardRegister struct{ word *uint32 }

func (r mappedBoardRegister) load() uint32 { return *r.word }

// One naturally aligned MMIO store.
func (r mappedBoardRegister) store(command uint32) { *r.word = command }

// runBoardCommand writes one command to the board power controller and waits
// for the device to acknowledge it. It does not use the vm daemon's BMC
// protocol: the device holds the power handles of the board's machines.
func runBoardCommand(ctx context.Context, command uint32) (resultErr error) {
	// Serialize the off/on transaction across shim invocations.
	unlock, err := lockBoardPower()
	if err != nil {
		return err
	}
	defer func() { resultErr = errors.Join(resultErr, unlock()) }()
	bar, err := os.OpenFile(boardRegisterPath, os.O_RDWR|unix.O_SYNC, 0) // #nosec G304 -- fixed register path in the BMC container; a variable only for tests
	if err != nil {
		return err
	}
	defer func() { resultErr = errors.Join(resultErr, bar.Close()) }()
	page, err := unix.Mmap(int(bar.Fd()), 0, 4096, unix.PROT_READ|unix.PROT_WRITE, unix.MAP_SHARED)
	if err != nil {
		return err
	}
	defer func() { resultErr = errors.Join(resultErr, unix.Munmap(page)) }()
	word := (*uint32)(unsafe.Pointer(&page[0])) // #nosec G103 -- first word of the page-aligned 4096-byte mapping made above
	return submitBoardCommand(ctx, mappedBoardRegister{word: word}, command)
}

// lockBoardPower takes the transaction lock without waiting and returns its
// release. Only a lock that another invocation holds reads "board power cycle
// busy"; any other failure names the lock path and keeps its cause, so that
// a broken lock is not mistaken for a command in flight.
func lockBoardPower() (func() error, error) {
	file, err := os.OpenFile(boardLockPath, os.O_CREATE|os.O_RDWR, 0o600) // #nosec G304 -- fixed lock path in the BMC container; a variable only for tests
	if err != nil {
		return nil, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "board power lock cannot be opened",
			Fields: []diagnostic.Field{{Label: "expected path", Value: boardLockPath}}, Cause: err}
	}
	if err := boardFlock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		if errors.Is(err, unix.EWOULDBLOCK) {
			return nil, errors.Join(fmt.Errorf("board power cycle busy: %w", err), file.Close())
		}
		return nil, errors.Join(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "board power lock cannot be taken",
			Fields: []diagnostic.Field{{Label: "expected path", Value: boardLockPath}}, Cause: err}, file.Close())
	}
	return func() error {
		if err := errors.Join(unix.Flock(int(file.Fd()), unix.LOCK_UN), file.Close()); err != nil {
			return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "board power lock cannot be released",
				Fields: []diagnostic.Field{{Label: "expected path", Value: boardLockPath}}, Cause: err}
		}
		return nil
	}, nil
}

// submitBoardCommand stores command unless the device is busy, then polls
// until the device reports the command's completed status, another status
// (a failure), or the deadline passes. A completed cycle reads back "on"; any
// other command reads back its own value.
func submitBoardCommand(ctx context.Context, register boardRegister, command uint32) error {
	ctx, cancel := context.WithTimeout(ctx, boardTimeout)
	defer cancel()
	ticker := time.NewTicker(boardPollInterval)
	defer ticker.Stop()
	if register.load() == boardStatusBusy {
		return fmt.Errorf("previous board operation is still in progress")
	}
	// A caller that was already cancelled must not start a board operation.
	if err := ctx.Err(); err != nil {
		return err
	}
	// The device owns both halves of a cycle, even if this process exits
	// before acknowledgement.
	register.store(command)
	want := command
	if command == boardCycle {
		want = boardStatusOn
	}
	for {
		status := register.load()
		if status == want {
			return nil
		}
		if status != boardStatusBusy {
			return fmt.Errorf("board command %d returned status %d", command, status)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}
