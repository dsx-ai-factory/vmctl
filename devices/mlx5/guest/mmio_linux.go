// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build linux && cgo

package guest

/*
#include <stdint.h>
#include <endian.h>

static uint64_t mlx5_control_read(void *address) {
    __sync_synchronize();
    uint64_t value = *(volatile uint64_t *)address;
    __sync_synchronize();
    return le64toh(value);
}

static void mlx5_control_write(void *address, uint64_t value) {
    __sync_synchronize();
    *(volatile uint64_t *)address = htole64(value);
    __sync_synchronize();
}
*/
import "C"

import (
	"errors"
	"fmt"
	"os"
	"unsafe"

	"github.com/nvidia-dev/vmctl/devices/mlx5/control"
	"github.com/nvidia-dev/vmctl/devices/mlx5/packet"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"golang.org/x/sys/unix"
)

// BAR maps a PCI sysfs resource file and holds an advisory exclusive lock for
// cooperating control processes. Callers serialize access and own Close.
type BAR struct {
	data     []byte
	file     *os.File
	readOnly bool
}

func OpenBAR(path string) (*BAR, error) { return openBAR(path, false, control.BARSize) }

// OpenPacketBAR maps the versioned packet mailbox, including jumbo buffers.
func OpenPacketBAR(path string) (*BAR, error) { return openBAR(path, false, packet.BARSize) }

// OpenSnapshotBAR permits concurrent read-only observers. Snapshot readers
// validate the generation before and after reading fields.
func OpenSnapshotBAR(path string) (*BAR, error) { return openBAR(path, true, control.BARSize) }
func openBAR(path string, readOnly bool, size int) (*BAR, error) {
	access, claim, protection := os.O_RDWR|unix.O_SYNC, unix.LOCK_EX|unix.LOCK_NB, unix.PROT_READ|unix.PROT_WRITE
	if readOnly {
		access = os.O_RDONLY | unix.O_SYNC
		claim = unix.LOCK_SH | unix.LOCK_NB
		protection = unix.PROT_READ
	}
	f, err := os.OpenFile(path, access, 0)
	if err != nil {
		return nil, barError("Cannot open device control BAR", path, err)
	}
	if err := unix.Flock(int(f.Fd()), claim); err != nil {
		return nil, barError("Cannot exclusively claim device control BAR", path, errors.Join(err, f.Close()))
	}
	info, err := f.Stat()
	if err != nil {
		return nil, barError("Cannot inspect device control BAR", path, errors.Join(err, f.Close()))
	}
	if info.Size() < int64(size) {
		kind := "control"
		if size == packet.BARSize {
			kind = "packet"
		}
		return nil, barError(fmt.Sprintf("Device %s BAR is smaller than %d bytes", kind, size), path, f.Close())
	}
	data, err := unix.Mmap(int(f.Fd()), 0, size, protection, unix.MAP_SHARED)
	if err != nil {
		return nil, barError("Cannot map device control BAR", path, errors.Join(err, f.Close()))
	}
	return &BAR{data: data, file: f, readOnly: readOnly}, nil
}

func barError(summary, path string, cause error) error {
	return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: summary, Fields: []diagnostic.Field{{Label: "BAR resource", Value: path}}, Cause: cause}
}

func (b *BAR) Read(offset uint64) (uint64, error) {
	if offset%8 != 0 || len(b.data) < 8 || offset > uint64(len(b.data))-8 {
		return 0, invalidBARAccess()
	}
	return uint64(C.mlx5_control_read(unsafe.Pointer(&b.data[offset]))), nil
}

func (b *BAR) Write(offset, value uint64) error {
	if b.readOnly {
		return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "Device snapshot BAR is read only"}
	}
	if offset%8 != 0 || len(b.data) < 8 || offset > uint64(len(b.data))-8 {
		return invalidBARAccess()
	}
	C.mlx5_control_write(unsafe.Pointer(&b.data[offset]), C.uint64_t(value))
	return nil
}

func invalidBARAccess() error {
	return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "Device control BAR access is unaligned, outside the mapping, or closed"}
}

func (b *BAR) Close() error {
	if b.data == nil {
		return nil
	}
	if err := unix.Munmap(b.data); err != nil {
		return barError("Cannot unmap device control BAR", "", err)
	}
	b.data = nil
	if err := b.file.Close(); err != nil {
		return barError("Cannot close device control BAR", "", err)
	}
	return nil
}
