// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build linux

package guest

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

type pollPort struct {
	framePort
	fd int
}

func (p *pollPort) PollFD() int { return p.fd }

func testPipe(t *testing.T) (*os.File, *os.File) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := w.Close(); err != nil {
			t.Error(err)
		}
	})
	return r, w
}

func TestInterruptWaitSleepsAndWakesWithoutPolling(t *testing.T) {
	for _, source := range []string{"interrupt", "tap", "cancel", "backpressure"} {
		t.Run(source, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			uio, irq := testPipe(t)
			config, err := os.Create(filepath.Join(t.TempDir(), "config"))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := config.Write([]byte{0, 0, 0, 0, 3, 4}); err != nil {
				t.Fatal(err)
			}
			waiter, err := newInterruptWaiter(ctx, uio, config)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := waiter.Close(); err != nil {
					t.Error(err)
				}
			})
			tap, packet := testPipe(t)
			t.Cleanup(func() {
				if err := tap.Close(); err != nil {
					t.Error(err)
				}
			})
			backend := &PacketBackend{order: []uint64{1}, ports: map[uint64]PacketPort{1: &pollPort{fd: int(tap.Fd())}}}
			if source == "backpressure" {
				backend.pending = []byte{1}
			}
			done := make(chan error, 1)
			go func() { done <- waiter.Wait(ctx, backend) }()
			if source == "backpressure" {
				if _, err := packet.Write([]byte{1}); err != nil {
					t.Fatal(err)
				}
			}
			select {
			case err := <-done:
				t.Fatalf("idle/blocked wait returned: %v", err)
			case <-time.After(30 * time.Millisecond):
			}
			switch source {
			case "cancel":
				cancel()
			case "tap":
				if _, err := packet.Write([]byte{1}); err != nil {
					t.Fatal(err)
				}
			default:
				if _, err := irq.Write([]byte{1, 0, 0, 0}); err != nil {
					t.Fatal(err)
				}
			}
			select {
			case err := <-done:
				if source == "cancel" {
					if !errors.Is(err, context.Canceled) {
						t.Fatal(err)
					}
				} else if err != nil {
					t.Fatal(err)
				}
			case <-time.After(time.Second):
				t.Fatal("readiness did not wake backend")
			}
			var command [2]byte
			if _, err := config.ReadAt(command[:], 4); err != nil {
				t.Fatal(err)
			}
			if command != [2]byte{3, 0} {
				t.Fatalf("INTx unmask changed other PCI bits: %x", command)
			}
		})
	}
}
