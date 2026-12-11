// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package virsh

import (
	"context"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestParseCommandMapsBoardPowerCommands(t *testing.T) {
	for verb, want := range map[string]uint32{"board-full-power-cycle": boardCycle, "board-prepare-host-reset": boardPrepareReset} {
		got, err := parseCommand([]string{"--connect", "vm:///system", verb, PowerTargetDomain})
		if err != nil {
			t.Fatalf("%s: %v", verb, err)
		}
		if got.boardCommand != want || got.request.Operation != "" || got.media != nil {
			t.Fatalf("%s: command = %#v", verb, got)
		}
		for _, arguments := range [][]string{{verb, "chosen-by-guest"}, {verb, PowerTargetDomain, "extra"}, {verb}} {
			if _, err := parseCommand(arguments); err == nil {
				t.Fatalf("%v was accepted", arguments)
			}
		}
	}
	// The register values are the device's contract; a renumbering must be deliberate.
	if boardCycle != 5 || boardPrepareReset != 6 || boardStatusOn != 2 || boardStatusBusy != 3 {
		t.Fatal("board power register values changed")
	}
}

// boardDevice stands in for the controller: a stored command makes it busy,
// and it then reports final. A nil final keeps it busy.
type boardDevice struct {
	mu       sync.Mutex
	status   uint32
	commands []uint32
	loads    int
	final    *uint32
}

func (d *boardDevice) load() uint32 {
	d.mu.Lock()
	defer d.mu.Unlock()
	// Busy for the first two polls after a command, then the final status.
	if d.status == boardStatusBusy && len(d.commands) > 0 && d.final != nil {
		if d.loads++; d.loads > 2 {
			d.status = *d.final
		}
	}
	return d.status
}

func (d *boardDevice) store(command uint32) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.commands, d.status, d.loads = append(d.commands, command), boardStatusBusy, 0
}

func fastBoardPolling(t *testing.T, timeout time.Duration) {
	t.Helper()
	oldTimeout, oldInterval := boardTimeout, boardPollInterval
	boardTimeout, boardPollInterval = timeout, time.Millisecond
	t.Cleanup(func() { boardTimeout, boardPollInterval = oldTimeout, oldInterval })
}

func TestBoardCommandWaitsForTheDeviceAcknowledgement(t *testing.T) {
	tests := []struct {
		name    string
		command uint32
		final   uint32
		failure string
	}{
		{name: "completed cycle reads back on", command: boardCycle, final: boardStatusOn},
		{name: "prepared reset reads back its own value", command: boardPrepareReset, final: boardPrepareReset},
		{name: "failed cycle", command: boardCycle, final: 4, failure: "board command 5 returned status 4"},
		{name: "cycle that only prepared a reset", command: boardCycle, final: boardPrepareReset, failure: "board command 5 returned status 6"},
		{name: "prepare that reports on", command: boardPrepareReset, final: boardStatusOn, failure: "board command 6 returned status 2"},
		{name: "unknown status", command: boardCycle, final: 0, failure: "board command 5 returned status 0"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			fastBoardPolling(t, 10*time.Second)
			device := &boardDevice{status: 1, final: &test.final}
			err := submitBoardCommand(t.Context(), device, test.command)
			if len(device.commands) != 1 || device.commands[0] != test.command {
				t.Fatalf("device saw commands %v, want one %d", device.commands, test.command)
			}
			if test.failure == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || err.Error() != test.failure {
				t.Fatalf("error = %v, want %q", err, test.failure)
			}
		})
	}
}

func TestBoardCommandLeavesABusyDeviceAlone(t *testing.T) {
	fastBoardPolling(t, 10*time.Second)
	device := &boardDevice{status: boardStatusBusy}
	err := submitBoardCommand(t.Context(), device, boardCycle)
	if err == nil || !strings.Contains(err.Error(), "still in progress") {
		t.Fatalf("error = %v", err)
	}
	if len(device.commands) != 0 {
		t.Fatalf("commands %v were written over a running operation", device.commands)
	}
}

// A cancelled caller, for example the shim after SIGTERM, must not start a
// board operation: nothing is stored and the cancellation is returned.
func TestBoardCommandIsNotSubmittedAfterCancellation(t *testing.T) {
	fastBoardPolling(t, time.Second)
	for _, command := range []uint32{boardCycle, boardPrepareReset} {
		device := &boardDevice{status: boardStatusOn}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		err := submitBoardCommand(ctx, device, command)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("command %d: error = %v, want context.Canceled", command, err)
		}
		if len(device.commands) != 0 {
			t.Fatalf("command %d was stored after cancellation: %v", command, device.commands)
		}
	}
}

func TestBoardCommandStopsWaitingAtItsDeadline(t *testing.T) {
	fastBoardPolling(t, 50*time.Millisecond)
	// The device accepts the command and never finishes.
	device := &boardDevice{status: 1}
	err := submitBoardCommand(t.Context(), device, boardCycle)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error = %v, want the deadline", err)
	}
	if len(device.commands) != 1 {
		t.Fatalf("device saw commands %v, want the one cycle", device.commands)
	}
}

// boardFiles points the shim at a lock file and at a file standing in for the
// controller's BAR0 resource. A plain file reads back what was stored.
func boardFiles(t *testing.T, initial uint32) string {
	t.Helper()
	directory := t.TempDir()
	register := filepath.Join(directory, "bar0")
	page := make([]byte, 4096)
	binary.NativeEndian.PutUint32(page, initial)
	if err := os.WriteFile(register, page, 0o600); err != nil {
		t.Fatal(err)
	}
	oldLock, oldRegister := boardLockPath, boardRegisterPath
	boardLockPath, boardRegisterPath = filepath.Join(directory, "board-power.lock"), register
	t.Cleanup(func() { boardLockPath, boardRegisterPath = oldLock, oldRegister })
	fastBoardPolling(t, 10*time.Second)
	return register
}

func boardFileWord(t *testing.T, path string) uint32 {
	t.Helper()
	data, err := os.ReadFile(path) // #nosec G304 -- register fixture in the test's temporary directory
	if err != nil || len(data) < 4 {
		t.Fatalf("read %s: %v", path, err)
	}
	return binary.NativeEndian.Uint32(data)
}

func TestBoardCommandWritesTheMappedRegisterWithoutTheDaemon(t *testing.T) {
	register := boardFiles(t, 1)
	// A plain file reads back the stored value, which is the completed status
	// of a prepared reset. No dialer: a board command must not use the
	// daemon's BMC protocol.
	output, err := Client{}.Run(t.Context(), []string{"--connect", "vm:///system", "board-prepare-host-reset", PowerTargetDomain})
	if err != nil || output != "" {
		t.Fatalf("output %q, error %v", output, err)
	}
	if got := boardFileWord(t, register); got != boardPrepareReset {
		t.Fatalf("register = %d, want %d", got, boardPrepareReset)
	}
	// A cycle is complete only when the device reports on; the file still
	// holds the command, so the shim reports that status as a failure.
	_, err = Client{}.Run(t.Context(), []string{"board-full-power-cycle", PowerTargetDomain})
	if err == nil || !strings.Contains(err.Error(), "board command 5 returned status 5") {
		t.Fatalf("error = %v", err)
	}
}

func TestBoardCommandsAreSerializedAcrossInvocations(t *testing.T) {
	register := boardFiles(t, 1)
	held, err := os.OpenFile(boardLockPath, os.O_CREATE|os.O_RDWR, 0o600) // #nosec G304 -- lock fixture in the test's temporary directory
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	if err := unix.Flock(int(held.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	err = runBoardCommand(t.Context(), boardPrepareReset)
	if err == nil || !strings.Contains(err.Error(), "board power cycle busy") {
		t.Fatalf("error = %v", err)
	}
	if got := boardFileWord(t, register); got != 1 {
		t.Fatalf("register = %d: a command was written while another invocation held the lock", got)
	}
}

// Only a held lock is contention. A lock that cannot be taken for another
// reason names the lock and keeps its cause, and writes no command.
func TestBoardLockFailureIsNotReportedAsBusy(t *testing.T) {
	register := boardFiles(t, 1)
	oldFlock := boardFlock
	boardFlock = func(int, int) error { return unix.ENOLCK }
	t.Cleanup(func() { boardFlock = oldFlock })
	err := runBoardCommand(t.Context(), boardCycle)
	if err == nil || strings.Contains(err.Error(), "busy") || !errors.Is(err, unix.ENOLCK) {
		t.Fatalf("error = %v, want a lock failure that wraps ENOLCK and is not contention", err)
	}
	if !strings.Contains(err.Error(), "board power lock cannot be taken") || !strings.Contains(err.Error(), boardLockPath) {
		t.Fatalf("error = %v, want the lock path named", err)
	}
	if got := boardFileWord(t, register); got != 1 {
		t.Fatalf("register = %d: a command was written without the lock", got)
	}
}

// A lock path that cannot be opened is reported as such, with its cause.
func TestBoardLockThatCannotBeOpenedNamesItsPath(t *testing.T) {
	boardFiles(t, 1)
	boardLockPath = filepath.Join(t.TempDir(), "absent", "board-power.lock")
	err := runBoardCommand(t.Context(), boardCycle)
	if err == nil || !errors.Is(err, os.ErrNotExist) || !strings.Contains(err.Error(), "board power lock cannot be opened") {
		t.Fatalf("error = %v, want an unopened lock that wraps the cause", err)
	}
}

func TestBoardCommandFailsWithoutTheDevice(t *testing.T) {
	boardFiles(t, 1)
	boardRegisterPath = filepath.Join(t.TempDir(), "absent")
	if err := runBoardCommand(t.Context(), boardCycle); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("error = %v, want a missing register", err)
	}
}
