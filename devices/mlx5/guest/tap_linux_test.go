// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build linux

package guest

import (
	"bytes"
	"errors"
	"net"
	"testing"

	"golang.org/x/sys/unix"
)

func TestTAPReadPreservesJumboFrameAndOversizeDetection(t *testing.T) {
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_DGRAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, fd := range fds {
			if err := unix.Close(fd); err != nil {
				t.Error(err)
			}
		}
	})
	port := tapPort{fd: fds[0]}
	for _, size := range []int{1572, 9238, 9239} {
		frame := bytes.Repeat([]byte{0x57}, size)
		if n, err := unix.Write(fds[1], frame); err != nil || n != len(frame) {
			t.Fatalf("send: %d %v", n, err)
		}
		got, ok, err := port.ReadFrame()
		if err != nil || !ok || !bytes.Equal(got, frame) {
			t.Fatalf("truncated %d-byte frame to %d: %v", size, len(got), err)
		}
	}
}

func TestTAPDownDropsPacketsButActiveIOFailureIsTerminal(t *testing.T) {
	for _, cause := range []error{unix.EIO, unix.ENETDOWN} {
		port := &tapPort{name: "mlx5h0", write: func(int, []byte) (int, error) { return 0, cause }}
		for _, flags := range []net.Flags{0, net.FlagUp} {
			port.link = func(name string) (*net.Interface, error) {
				if name != "mlx5h0" {
					t.Fatalf("wrong TAP %q", name)
				}
				return &net.Interface{Flags: flags}, nil
			}
			accepted, err := port.WriteFrame(make([]byte, 60))
			if flags == 0 && (!accepted || err != nil) {
				t.Fatalf("down TAP should drop without restarting backend: %v %v", accepted, err)
			}
			if flags != 0 && (accepted || !errors.Is(err, cause)) {
				t.Fatalf("active TAP failure was hidden: %v %v", accepted, err)
			}
		}
		port.link = func(string) (*net.Interface, error) { return nil, unix.ENODEV }
		if accepted, err := port.WriteFrame(make([]byte, 60)); accepted || !errors.Is(err, cause) || !errors.Is(err, unix.ENODEV) {
			t.Fatalf("state lookup error lost: %v %v", accepted, err)
		}
	}
}
