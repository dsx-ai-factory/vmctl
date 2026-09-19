// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build linux

package guest

import (
	"errors"
	"net"
	"testing"

	"golang.org/x/sys/unix"
)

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
