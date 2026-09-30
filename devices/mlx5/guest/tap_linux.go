// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build linux

package guest

import (
	"errors"
	"fmt"
	"golang.org/x/sys/unix"
	"net"

	"github.com/nvidia-dev/vmctl/devices/mlx5/packet"
)

type tapPort struct {
	fd    int
	name  string
	write func(int, []byte) (int, error)
	link  func(string) (*net.Interface, error)
}

// OpenTAP creates nonpersistent interfaces owned by this backend process.
// Linux networking policy (addresses, bridge membership, OVS) is configured by
// the DPU OS. Closing the last file descriptor removes the interface.
func OpenTAP(role, function uint16) (PacketPort, error) {
	prefix := "h"
	if role == 2 {
		prefix = "d"
	} else if role == 3 {
		prefix = "b"
	} else if role != 1 {
		return nil, failure("Invalid device TAP role", nil)
	}
	request, err := unix.NewIfreq(fmt.Sprintf("mlx5%s%d", prefix, function))
	if err != nil {
		return nil, failure("Cannot prepare device TAP interface", err)
	}
	request.SetUint16(unix.IFF_TAP | unix.IFF_NO_PI)
	fd, err := unix.Open("/dev/net/tun", unix.O_RDWR|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, failure("Cannot open device TAP interface", err)
	}
	if err := unix.IoctlIfreq(fd, unix.TUNSETIFF, request); err != nil {
		return nil, failure("Cannot create device TAP interface", errors.Join(err, unix.Close(fd)))
	}
	return &tapPort{fd: fd, name: request.Name(), write: unix.Write, link: net.InterfaceByName}, nil
}

func (t *tapPort) PollFD() int { return t.fd }

func (t *tapPort) Close() error {
	if err := unix.Close(t.fd); err != nil {
		return failure("Cannot close device TAP interface", err)
	}
	return nil
}
func (t *tapPort) ReadFrame() ([]byte, bool, error) {
	// Read one byte beyond the limit so oversized packets are rejected by the
	// backend rather than truncated into an apparently valid maximum frame.
	var frame [packet.MaxFrame + 1]byte
	n, err := unix.Read(t.fd, frame[:])
	if errors.Is(err, unix.EAGAIN) || errors.Is(err, unix.EWOULDBLOCK) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, failure("Cannot read device TAP packet", err)
	}
	return frame[:n], n != 0, nil
}
func (t *tapPort) WriteFrame(frame []byte) (bool, error) {
	n, err := t.write(t.fd, frame)
	if errors.Is(err, unix.EAGAIN) || errors.Is(err, unix.EWOULDBLOCK) {
		return false, nil
	}
	if errors.Is(err, unix.EIO) || errors.Is(err, unix.ENETDOWN) {
		link, lookupErr := t.link(t.name)
		if lookupErr != nil {
			return false, failure("Cannot inspect device TAP state", errors.Join(err, lookupErr))
		}
		if link.Flags&net.FlagUp == 0 {
			// Linux rejects writes to a down TAP. Consume the frame as ordinary
			// link-down packet loss while DPU networking policy configures it.
			return true, nil
		}
	}
	if err != nil {
		return false, failure("Cannot write device TAP packet", err)
	}
	if n != len(frame) {
		return false, failure("Device TAP accepted an incomplete packet", nil)
	}
	return true, nil
}
