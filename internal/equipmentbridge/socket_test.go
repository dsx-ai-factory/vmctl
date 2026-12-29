// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package equipmentbridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/NVIDIA/vmctl/internal/diagnostic"
)

func privatePath(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, "power.sock")
}

func TestSocketGuards(t *testing.T) {
	path := privatePath(t)
	dir := filepath.Dir(path)
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ path, want string }{
		{"power.sock", "EquipmentBridge requires a clean absolute socket path\n  socket path: power.sock"},
		{path, "EquipmentBridge requires a private socket directory owned by the current user\n  socket path: " + path + "\n  hint: choose a directory you own with mode 0700"},
	} {
		if _, _, err := listen(tc.path); err == nil || err.Error() != tc.want {
			t.Fatalf("listen(%q) error = %v, want %q", tc.path, err, tc.want)
		}
	}
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	l, node, err := listen(path)
	if err != nil {
		t.Fatal(err)
	}
	// The identity snapshot returned by listen predates chmod. Check the live socket.
	current, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(current, node) || current.Mode().Perm() != 0600 {
		t.Fatalf("socket mode %v", current.Mode())
	}
	if _, _, err := listen(path); !errors.Is(err, syscall.EADDRINUSE) {
		t.Fatalf("second listener: %v", err)
	}
	if err := os.Rename(path, path+".moved"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("existing file"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := closeSocket(l, node); err != nil {
		t.Fatal(err)
	}
	if _, _, err := listen(path); !errors.Is(err, syscall.EADDRINUSE) {
		t.Fatalf("occupied socket path: %v", err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "existing file" {
		t.Fatalf("replacement file changed: %q, %v", data, err)
	}
}

func TestListenerClosePreservesSuccessor(t *testing.T) {
	path := privatePath(t)
	l, original, err := listen(path)
	if err != nil {
		t.Fatal(err)
	}
	// Simulate replacement after the identity check but before the final
	// descriptor close. That close must never unlink the public path.
	if err := os.Rename(path, path+".old"); err != nil {
		t.Fatal(err)
	}
	next, node, err := listen(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := closeSocket(next, node); err != nil {
			t.Error(err)
		}
	}()
	// The replacement won the race. Cleanup must restore the captured
	// successor, then close the original without unlinking the successor.
	if err := detachSocket(path, original); err != nil {
		t.Fatal(err)
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	conn, err := net.DialTimeout("unix", path, time.Second)
	if err != nil {
		t.Fatalf("replacement listener lost its address: %v", err)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestSocketHandoffWaitsForDirectoryLock(t *testing.T) {
	path := privatePath(t)
	// Hold the same directory lock as another process doing a handoff.
	// Neither binding nor retiring the shared name can proceed until release.
	locked := func(operation func() error) {
		t.Helper()
		dir, err := os.Open(filepath.Dir(path))
		if err != nil {
			t.Fatal(err)
		}
		if err := syscall.Flock(int(dir.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			t.Fatal(errors.Join(err, dir.Close()))
		}
		done := make(chan error, 1)
		go func() { done <- operation() }()
		select {
		case err := <-done:
			t.Fatalf("changed the socket under another owner's lock: %v", errors.Join(err, dir.Close()))
		case <-time.After(50 * time.Millisecond):
		}
		if err := dir.Close(); err != nil {
			t.Fatal(err)
		}
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("socket operation blocked after lock release")
		}
	}
	var l *net.UnixListener
	var node os.FileInfo
	locked(func() error {
		var err error
		l, node, err = listen(path)
		return err
	})
	locked(func() error { return closeSocket(l, node) })
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("socket remained after handoff: %v", err)
	}
}

func TestSocketSessions(t *testing.T) {
	path := privatePath(t)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- serve(ctx, path, func(_ context.Context, frame []byte) response {
			switch string(frame) {
			case "read":
				return reading(1, 0)
			case "stop":
				r := success(2)
				r.stop = true
				return r
			default:
				t.Errorf("unexpected frame of %d bytes", len(frame))
				return success(0)
			}
		})
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(3 * time.Second):
			t.Error("idle connection stalled shutdown")
		}
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("socket remained after close: %v", err)
		}
	})
	dial := func() *net.UnixConn {
		t.Helper()
		until := time.Now().Add(3 * time.Second)
		for {
			c, err := net.DialUnix("unix", nil, &net.UnixAddr{Net: "unix", Name: path})
			if err == nil {
				if err := c.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
					t.Fatal(err)
				}
				return c
			}
			if time.Now().After(until) || !(errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ECONNREFUSED)) {
				t.Fatal(err)
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	idle := dial()
	if err := checkPeer(idle, os.Geteuid()+1); !diagnostic.IsCode(err, diagnostic.CodePermission) || err.Error() != fmt.Sprintf("EquipmentBridge peer was denied\n  expected user ID: %d", os.Geteuid()+1) {
		t.Errorf("mismatched peer: %v", err)
	}
	defer func() {
		cancel()
		if _, err := idle.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
			t.Errorf("idle connection: %v", err)
		}
		if err := idle.Close(); err != nil {
			t.Error(err)
		}
	}()
	// A truncated final frame or a frame without a newline in the allowed
	// buffer must never reach the handler. The listener remains available.
	for _, bad := range []string{"partial", strings.Repeat("a", maxFrame)} {
		c := dial()
		if _, err := io.WriteString(c, bad); err != nil {
			t.Fatal(err)
		}
		if err := c.CloseWrite(); err != nil {
			t.Fatal(err)
		}
		if _, err := c.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
			t.Fatalf("incomplete frame: %v", err)
		}
		if err := c.Close(); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		c := dial()
		for _, part := range []string{"re", "ad\nstop\nignored\n"} {
			if _, err := io.WriteString(c, part); err != nil {
				t.Fatal(err)
			}
		}
		dec := json.NewDecoder(c)
		var first, last response
		if err := dec.Decode(&first); err != nil || first.ID != 1 || !first.OK || first.Value == nil || *first.Value != 0 {
			t.Fatalf("read: %+v %v", first, err)
		}
		if err := dec.Decode(&last); err != nil || last.ID != 2 || !last.OK {
			t.Fatalf("stop: %+v %v", last, err)
		}
		if err := dec.Decode(&last); !errors.Is(err, io.EOF) {
			t.Fatalf("session did not stop: %v", err)
		}
		if err := c.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSocketDeadline(t *testing.T) {
	ctx, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer cancel()
	err := serve(ctx, privatePath(t), nil)
	const want = "EquipmentBridge listener reached the command deadline\n  hint: start a new EquipmentBridge command and client session"
	if !errors.Is(err, context.DeadlineExceeded) || err.Error() != want {
		t.Fatalf("deadline = %v, want %q", err, want)
	}
}
