// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build linux

package guest

import (
	"context"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

// InterruptWaiter uses the generic PCI UIO driver's INTx notification and TAP
// readiness. The UIO interrupt handler masks PCI INTx; userspace acknowledges
// the device generation, then clears that mask before sleeping again.
type InterruptWaiter struct {
	uio, config, cancelRead *os.File
	stop                    chan struct{}
	done                    chan error
}

func OpenInterruptWaiter(ctx context.Context, resource string) (*InterruptWaiter, error) {
	directory := filepath.Dir(resource)
	if err := bindServerUIO(directory); err != nil {
		return nil, err
	}
	paths, err := filepath.Glob(filepath.Join(directory, "uio", "uio*"))
	if err != nil {
		return nil, failure("Cannot discover device UIO interrupt", err)
	}
	if len(paths) != 1 {
		return nil, failure("Device server requires one UIO interrupt interface", nil)
	}
	uio, err := os.OpenFile(filepath.Join("/dev", filepath.Base(paths[0])), os.O_RDWR|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, failure("Cannot open device UIO interrupt", err)
	}
	// #nosec G304 -- The administrator selects the PCI resource; bindServerUIO verifies the server identity first.
	config, err := os.OpenFile(filepath.Join(directory, "config"), os.O_RDWR, 0)
	if err != nil {
		return nil, failure("Cannot open device PCI interrupt control", errors.Join(err, uio.Close()))
	}
	return newInterruptWaiter(ctx, uio, config)
}

func newInterruptWaiter(ctx context.Context, uio, config *os.File) (*InterruptWaiter, error) {
	reader, writer, err := os.Pipe()
	if err != nil {
		return nil, failure("Cannot create device interrupt cancellation pipe", errors.Join(err, uio.Close(), config.Close()))
	}
	w := &InterruptWaiter{uio: uio, config: config, cancelRead: reader, stop: make(chan struct{}), done: make(chan error, 1)}
	go func() {
		select {
		case <-ctx.Done():
		case <-w.stop:
		}
		// Closing the sole writer makes the cancellation FD readable via HUP.
		// The owning Close joins this goroutine and returns any close failure.
		w.done <- writer.Close()
	}()
	return w, nil
}

func bindServerUIO(directory string) error {
	for _, field := range [][2]string{{"vendor", "0x1234"}, {"device", "0x11f2"}} {
		name, want := field[0], field[1]
		// #nosec G304 -- Read the fixed PCI identity attributes beside the administrator-selected resource.
		value, err := os.ReadFile(filepath.Join(directory, name))
		if err != nil {
			return failure("Cannot identify device server for UIO", err)
		}
		if strings.TrimSpace(string(value)) != want {
			return failure("UIO binding requires the mlx5 server attachment", nil)
		}
	}
	driver, err := os.Readlink(filepath.Join(directory, "driver"))
	if err == nil {
		if filepath.Base(driver) != "uio_pci_generic" && filepath.Base(driver) != "mlx5_packet_dma" {
			return failure("Device server is already bound to another driver", nil)
		}
		return nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return failure("Cannot inspect device server driver", err)
	}
	if _, err := os.Stat("/sys/bus/pci/drivers/uio_pci_generic"); err != nil {
		return failure("Device server requires the uio_pci_generic kernel module", err)
	}
	if err := os.WriteFile(filepath.Join(directory, "driver_override"), []byte("uio_pci_generic\n"), 0600); err != nil {
		return failure("Cannot select device server UIO driver", err)
	}
	if err := os.WriteFile("/sys/bus/pci/drivers_probe", []byte(filepath.Base(directory)+"\n"), 0600); err != nil {
		return failure("Cannot bind device server UIO driver", err)
	}
	return nil
}

func (w *InterruptWaiter) Close() error {
	if w.stop == nil {
		return nil
	}
	close(w.stop)
	cancelErr := <-w.done
	w.stop = nil
	if err := errors.Join(cancelErr, w.cancelRead.Close(), w.uio.Close(), w.config.Close()); err != nil {
		return failure("Cannot close device interrupt wait", err)
	}
	return nil
}

func (w *InterruptWaiter) Wait(ctx context.Context, packets *PacketBackend) error {
	var command [1]byte
	if _, err := w.config.ReadAt(command[:], 5); err != nil {
		return failure("Cannot read device PCI interrupt mask", err)
	}
	command[0] &^= 4 // PCI_COMMAND_INTX_DISABLE (bit 10).
	if _, err := w.config.WriteAt(command[:], 5); err != nil {
		return failure("Cannot enable device PCI interrupt", err)
	}
	uioFD, err := pollDescriptor(w.uio.Fd(), unix.POLLIN)
	if err != nil {
		return err
	}
	cancelFD, err := pollDescriptor(w.cancelRead.Fd(), unix.POLLIN)
	if err != nil {
		return err
	}
	fds := []unix.PollFd{uioFD, cancelFD}
	sources := []uint64{0, 0}
	for _, id := range packets.order {
		interest := int16(0)
		if len(packets.pending) == 0 {
			interest |= unix.POLLIN
		}
		if packets.rxBlocked == id {
			interest |= unix.POLLOUT
		}
		if interest == 0 {
			continue
		}
		port, ok := packets.ports[id].(interface{ PollFD() int })
		if !ok {
			return failure("Device packet port requires readiness notifications", nil)
		}
		fd := port.PollFD()
		if fd < 0 {
			return failure("Device packet descriptor is invalid", nil)
		}
		poll, err := pollDescriptor(uintptr(fd), interest)
		if err != nil {
			return err
		}
		fds = append(fds, poll)
		sources = append(sources, id)
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, err := unix.Poll(fds, -1); err != nil {
			if errors.Is(err, unix.EINTR) {
				continue
			}
			return failure("Cannot wait for device packets and interrupts", err)
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		for _, fd := range fds {
			if fd.Revents&(unix.POLLERR|unix.POLLHUP|unix.POLLNVAL) != 0 {
				return failure("Device packet or interrupt descriptor closed", nil)
			}
		}
		if fds[0].Revents&unix.POLLIN != 0 {
			var counter [4]byte
			n, err := unix.Read(int(w.uio.Fd()), counter[:])
			if err != nil {
				return failure("Cannot consume device interrupt", err)
			}
			if n != len(counter) {
				return failure("Device interrupt counter is incomplete", nil)
			}
		}
		packets.ready = make(map[uint64]bool)
		for i := 2; i < len(fds); i++ {
			if fds[i].Revents&unix.POLLIN != 0 {
				packets.ready[sources[i]] = true
			}
		}
		return nil
	}
}

func pollDescriptor(fd uintptr, interest int16) (unix.PollFd, error) {
	if fd > math.MaxInt32 {
		return unix.PollFd{}, failure("Device packet descriptor is invalid", nil)
	}
	return unix.PollFd{Fd: int32(fd), Events: interest}, nil
}
