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
	"io"
	"log"
	"os"
	"path/filepath"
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
	bulk     *packetDMAFile
}

func OpenBAR(path string) (*BAR, error) { return openBAR(path, false, control.BARSize) }

// OpenPacketBAR maps the versioned packet mailbox, including jumbo buffers.
func OpenPacketBAR(path string) (*BAR, error) {
	b, err := openBAR(path, false, packet.BARSize)
	if err != nil {
		return nil, err
	}
	mode := os.Getenv("VM_MLX5_PACKET_COPY")
	if mode != "" && mode != "dma" && mode != "mmio" {
		return nil, failure("Invalid packet copy mode; expected dma or mmio", b.Close())
	}
	features, err := b.Read(packet.Features)
	if err != nil {
		return nil, errors.Join(err, b.Close())
	}
	if mode != "mmio" && features&packet.FeatureDMA != 0 {
		node := filepath.Join("/dev", "mlx5-packet-"+filepath.Base(filepath.Dir(path)))
		f, err := os.OpenFile(node, os.O_RDWR, 0)
		if err == nil {
			b.bulk = &packetDMAFile{file: f}
			ready, err := b.Read(packet.BatchRXReady)
			if err != nil {
				return nil, errors.Join(err, b.Close())
			}
			if features&packet.FeatureBatchRX != 0 && ready == 1 {
				b.bulk.batch = make([]byte, packet.BatchSize)
			}
			if features&packet.FeatureBatchTX != 0 && os.Getenv("VM_MLX5_PACKET_TX_BATCH") != "0" {
				ready, err := b.Read(packet.BatchTXReady)
				if err != nil {
					return nil, errors.Join(err, b.Close())
				}
				b.bulk.txBatch = ready == 1
			}
		} else if mode == "dma" || !errors.Is(err, os.ErrNotExist) {
			return nil, barError("Cannot open device packet DMA buffers", node, errors.Join(err, b.Close()))
		}
	}
	if mode == "dma" && b.bulk == nil {
		return nil, failure("Device packet DMA is unavailable", b.Close())
	}
	if b.bulk != nil {
		log.Printf("mlx5 packet transport: DMA buffers")
		if b.bulk.batch != nil {
			log.Printf("mlx5 packet transport: batch RX (up to %d frames)", packet.BatchCount)
		}
		if b.bulk.txBatch {
			log.Printf("mlx5 packet transport: batch TX (up to %d frames)", packet.BatchCount)
		}
	} else {
		log.Printf("mlx5 packet transport: MMIO payload copy")
	}
	return b, nil
}

type packetDMAFile struct {
	file    *os.File
	batch   []byte
	txBatch bool
}

func (b *BAR) PacketTXBatchBuffers() PacketTXBatchBuffers {
	if b.bulk == nil || !b.bulk.txBatch {
		return nil
	}
	return b.bulk
}
func (d *packetDMAFile) WritePacketBatch(data []byte) error {
	if len(data) != packet.BatchSize {
		return failure("Device TX batch has an invalid size", nil)
	}
	n, err := d.file.Write(data)
	if err == nil && n != len(data) {
		err = io.ErrShortWrite
	}
	if err != nil {
		return failure("Cannot transmit device DMA packet batch", err)
	}
	return nil
}

func (b *BAR) PacketBatchBuffers() PacketBatchBuffers {
	if b.bulk == nil || b.bulk.batch == nil {
		return nil
	}
	return b.bulk
}

func (d *packetDMAFile) ReadPacketBatch() ([]byte, error) {
	n, err := d.file.Read(d.batch)
	if err != nil {
		return nil, failure("Cannot receive device DMA packet batch", err)
	}
	return d.batch[:n], nil
}

func (b *BAR) PacketBuffers() PacketBuffers {
	if b.bulk == nil {
		return nil
	}
	return b.bulk
}
func (d *packetDMAFile) ReadPacket(frame []byte) error {
	n, err := d.file.Read(frame)
	if err == nil && n != len(frame) {
		err = io.ErrUnexpectedEOF
	}
	if err != nil {
		return failure("Cannot receive device DMA packet", err)
	}
	return nil
}
func (d *packetDMAFile) WritePacket(frame []byte) error {
	n, err := d.file.Write(frame)
	if err == nil && n != len(frame) {
		err = io.ErrShortWrite
	}
	if err != nil {
		return failure("Cannot transmit device DMA packet", err)
	}
	return nil
}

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
	// Closing the kernel endpoint revokes DMA addresses before buffers are freed.
	if b.bulk != nil {
		err := b.bulk.file.Close()
		b.bulk = nil
		if err != nil {
			return errors.Join(failure("Cannot release device packet DMA buffers", err), b.Close())
		}
	}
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
