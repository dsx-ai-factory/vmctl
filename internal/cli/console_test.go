// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/internal/state"
)

type interactiveConsoleConnectorFunc func(context.Context, domain.Machine) (io.ReadWriteCloser, error)

func (fn interactiveConsoleConnectorFunc) ConnectConsole(ctx context.Context, machine domain.Machine) (io.ReadWriteCloser, error) {
	return fn(ctx, machine)
}

func TestCopyConsoleInputUsesLineStartEscapes(t *testing.T) {
	var guest, notices bytes.Buffer
	err := copyConsoleInput(strings.NewReader("login\r~?~~root\rnot~.escape\r~x\r~."), &guest, &notices)
	if !errors.Is(err, errConsoleDetach) {
		t.Fatalf("copyConsoleInput() error = %v", err)
	}
	if got, want := guest.String(), "login\r~root\rnot~.escape\r~x\r"; got != want {
		t.Fatalf("guest input = %q, want %q", got, want)
	}
	if notices.String() != consoleEscapeHelp {
		t.Fatalf("escape help = %q, want %q", notices.String(), consoleEscapeHelp)
	}
}

func TestCopyConsoleInputFlushesPendingEscapeAtEOF(t *testing.T) {
	var guest bytes.Buffer
	err := copyConsoleInput(strings.NewReader("command\r~"), &guest, io.Discard)
	if !errors.Is(err, io.EOF) {
		t.Fatalf("copyConsoleInput() error = %v", err)
	}
	if got, want := guest.String(), "command\r~"; got != want {
		t.Fatalf("guest input = %q, want %q", got, want)
	}
}

func TestRunConsoleSessionCancellationUnblocksTerminalInput(t *testing.T) {
	input, inputWriter, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = input.Close(); _ = inputWriter.Close() })
	connection, guest := net.Pipe()
	t.Cleanup(func() { _ = guest.Close() })
	ctx, cancel := context.WithCancel(t.Context())
	result := make(chan error, 1)
	go func() {
		result <- runConsoleSession(ctx, connection, input, io.Discard, io.Discard)
	}()
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("runConsoleSession() error = %v, want context cancellation", err)
		}
	case <-time.After(time.Second):
		t.Fatal("runConsoleSession() did not unblock terminal input after cancellation")
	}
}

func TestConsolePollFDRejectsDescriptorOutsidePollRange(t *testing.T) {
	fd := uintptr(math.MaxInt32) + 1
	_, err := consolePollFD(fd)
	want := "console terminal file descriptor 2147483648 exceeds poll limit 2147483647"
	if err == nil || err.Error() != want {
		t.Fatalf("consolePollFD(%d) error = %q, want %q", fd, err, want)
	}
}

func TestMachineConsoleAttachesAndDetachesWithSSHStyleEscape(t *testing.T) {
	var stdout, stderr bytes.Buffer
	c := newTestCLI(&stdout, &stderr)
	c.Store = state.MustNew(t.TempDir())
	c.Reconciler = nil
	c.Stdin = strings.NewReader("root\r~.")
	if err := c.Store.Add(t.Context(), domain.Machine{ID: "node-id", Name: "node", State: domain.MachineRunning}); err != nil {
		t.Fatal(err)
	}
	client, guest := net.Pipe()
	t.Cleanup(func() { _ = guest.Close() })
	c.InteractiveConsole = interactiveConsoleConnectorFunc(func(_ context.Context, machine domain.Machine) (io.ReadWriteCloser, error) {
		if machine.Name != "node" {
			t.Fatalf("console machine = %q", machine.Name)
		}
		return client, nil
	})
	guestInput := make(chan string, 1)
	go func() {
		data, _ := io.ReadAll(guest)
		guestInput <- string(data)
	}()

	if code := c.Run(t.Context(), []string{"machine", "console", "node"}); code != 0 {
		t.Fatalf("console code = %d, stderr = %q", code, stderr.String())
	}
	if got, want := <-guestInput, "root\r"; got != want {
		t.Fatalf("guest input = %q, want %q", got, want)
	}
	if stdout.Len() != 0 {
		t.Fatalf("console stdout = %q", stdout.String())
	}
	wantStderr := "Connected to node. Escape character is '~'.\n\r\nConnection to node closed.\r\n"
	if stderr.String() != wantStderr {
		t.Fatalf("console stderr = %q, want %q", stderr.String(), wantStderr)
	}
}

func TestMachineConsoleRequiresExactlyOneMachine(t *testing.T) {
	var stdout, stderr bytes.Buffer
	c := newTestCLI(&stdout, &stderr)
	c.Store = state.MustNew(t.TempDir())

	if code := c.Run(t.Context(), []string{"machine", "console"}); code != 2 {
		t.Fatalf("console code = %d, want 2", code)
	}
	want := "vm: machine is required\n" +
		"  command: vm machine console\n" +
		"  usage: vm machine console <machine>\n"
	if stderr.String() != want || stdout.Len() != 0 {
		t.Fatalf("console stdout = %q, stderr = %q, want stderr %q", stdout.String(), stderr.String(), want)
	}
}

func TestMachineConsoleCompletionOffersMachineNames(t *testing.T) {
	var stdout, stderr bytes.Buffer
	c := newTestCLI(&stdout, &stderr)
	c.Store = state.MustNew(t.TempDir())
	c.Reconciler = nil
	if err := c.Store.Add(t.Context(), domain.Machine{ID: "node-id", Name: "node", State: domain.MachineRunning}); err != nil {
		t.Fatal(err)
	}

	if code := c.Run(t.Context(), []string{"__complete", "machine", "console", "no"}); code != 0 {
		t.Fatalf("completion code = %d, stderr = %q", code, stderr.String())
	}
	if got, want := stdout.String(), "node\n"; got != want {
		t.Fatalf("completion = %q, want %q", got, want)
	}
}
