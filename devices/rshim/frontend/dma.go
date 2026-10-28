// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package frontend

import (
	"encoding/binary"
	"errors"
	"fmt"
	"log"

	"github.com/nvidia-dev/vmctl/devices/rshim/model"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/pkg/device"
)

type dmaDescriptor struct {
	address, length, session uint64
}

type dmaState struct {
	descriptor                 dmaDescriptor
	accepted                   dmaDescriptor
	session, completed, status uint64
}

// SetDMA installs the attachment's memory capability during setup. It is used
// only by a synchronous doorbell callback, never by a background worker.
func (f *Frontend) SetDMA(memory device.Memory) { f.memory = memory }

// ReadDMACapability exposes only immutable discovery data. The native frontend
// owns capability ID, next pointer and length (bytes zero through two).
func ReadDMACapability(offset uint64, size uint32) uint64 {
	if (size != 1 && size != 2 && size != 4) || offset%uint64(size) != 0 || offset >= model.DMACapabilityBytes || uint64(size) > model.DMACapabilityBytes-offset {
		return 0
	}
	var data [model.DMACapabilityBytes]byte
	data[3] = model.DMAVersion
	binary.LittleEndian.PutUint32(data[4:], model.DMAMagic)
	// BAR index zero is already encoded at byte eight.
	binary.LittleEndian.PutUint32(data[12:], uint32(model.DMARegisterBase))
	binary.LittleEndian.PutUint32(data[16:], uint32(model.DMARegisterSpan))
	binary.LittleEndian.PutUint32(data[20:], model.DMAMaxChunk)
	binary.LittleEndian.PutUint32(data[24:], model.DMAFlags)
	var value uint64
	for i := uint32(0); i < size; i++ {
		value |= uint64(data[offset+uint64(i)]) << (8 * i)
	}
	return value
}

func dmaRegister(offset uint64) bool {
	return offset >= model.DMARegisterBase && offset < model.DMARegisterBase+model.DMARegisterSpan
}

func (f *Frontend) syncDMASession() {
	session := f.board.Session()
	if session != f.dma.session {
		status := model.DMAIdle
		if f.dma.session != 0 {
			status = model.DMAStale
		}
		f.dma = dmaState{session: session, status: status}
	}
}

// ResetDMA clears staged guest addresses without resetting the DPU or dropping
// accepted bytes. Retaining the completed sequence and descriptor prevents a
// function reset from making an accepted submission replayable. Terminal
// frontend faults remain terminal; function reset does not clear f.fault.
func (f *Frontend) ResetDMA() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.syncDMASession()
	f.dma.descriptor = dmaDescriptor{}
	f.dma.status = model.DMAIdle
}

func (f *Frontend) rejectDMA(status uint64, operation string, cause error) error {
	f.dma.status = status
	code := diagnostic.CodeInvalidInput
	if status == model.DMAStale {
		code = diagnostic.CodeConflict
	} else if status == model.DMAFault || status == model.DMAUnavailable || status == model.DMABusy {
		code = diagnostic.CodeUnavailable
	}
	return &diagnostic.Error{Code: code, Summary: "RShim boot DMA request failed", Fields: []diagnostic.Field{
		{Label: "operation", Value: operation},
		{Label: "DMA address", Value: fmt.Sprintf("0x%x", f.dma.descriptor.address)},
		{Label: "chunk bytes", Value: fmt.Sprint(f.dma.descriptor.length)},
		{Label: "expected DPU session", Value: fmt.Sprint(f.dma.descriptor.session)},
		{Label: "current DPU session", Value: fmt.Sprint(f.dma.session)},
	}, Cause: cause}
}

// The optional protocol reports recoverable failures in its status register.
// Render each diagnostic once at this MMIO boundary rather than terminating
// the attachment (the legacy register failure policy remains unchanged).
func warnDMA(err error) { log.Printf("rshim: warning: %v", err) }

func (f *Frontend) readDMA(offset uint64, size uint32) (uint64, error) {
	f.syncDMASession()
	if size != 8 || offset%8 != 0 {
		return ^uint64(0), f.rejectDMA(model.DMAInvalid, "read register", fmt.Errorf("register 0x%x requires an aligned 8-byte access, got %d: %w", offset, size, model.ErrAccess))
	}
	switch offset {
	case model.DMAAddress:
		return f.dma.descriptor.address, nil
	case model.DMALength:
		return f.dma.descriptor.length, nil
	case model.DMASession:
		return f.dma.session, nil
	case model.DMAExpectedSession:
		return f.dma.descriptor.session, nil
	case model.DMACompleted:
		return f.dma.completed, nil
	case model.DMAStatus:
		return f.dma.status, nil
	case model.DMAMaximum:
		return model.DMAMaxChunk, nil
	default:
		return ^uint64(0), f.rejectDMA(model.DMAInvalid, "read register", fmt.Errorf("register 0x%x is not readable: %w", offset, model.ErrAccess))
	}
}

func (f *Frontend) writeDMA(offset, value uint64, size uint32) error {
	f.syncDMASession()
	if size != 8 || offset%8 != 0 {
		return f.rejectDMA(model.DMAInvalid, "write register", fmt.Errorf("register 0x%x requires an aligned 8-byte access, got %d: %w", offset, size, model.ErrAccess))
	}
	switch offset {
	case model.DMAAddress:
		f.dma.descriptor.address = value
	case model.DMALength:
		f.dma.descriptor.length = value
	case model.DMAExpectedSession:
		f.dma.descriptor.session = value
	case model.DMADoorbell:
		return f.submitDMA(value)
	default:
		return f.rejectDMA(model.DMAInvalid, "write register", fmt.Errorf("register 0x%x is not writable: %w", offset, model.ErrAccess))
	}
	return nil
}

func (f *Frontend) dmaQueueError(err error) error {
	status := model.DMAUnavailable
	if errors.Is(err, model.ErrStale) {
		// A lifecycle worker can invalidate the session while Read copies.
		f.syncDMASession()
		status = model.DMAStale
	} else if errors.Is(err, model.ErrFull) {
		status = model.DMABusy
	}
	return f.rejectDMA(status, "enqueue chunk", err)
}

func (f *Frontend) submitDMA(sequence uint64) error {
	d := f.dma.descriptor
	if d.session != f.dma.session {
		return f.rejectDMA(model.DMAStale, "submit chunk", model.ErrStale)
	}
	if sequence == 0 || d.address%8 != 0 || d.length == 0 || d.length%8 != 0 || d.length > model.DMAMaxChunk || d.address > ^uint64(0)-d.length {
		return f.rejectDMA(model.DMAInvalid, "validate descriptor", fmt.Errorf("sequence %d must be nonzero; DMA address and length must be aligned to 8 bytes, non-overflowing, and length within 8..%d: %w", sequence, model.DMAMaxChunk, model.ErrAccess))
	}
	available, err := f.board.BootDMAAvailable(d.session)
	if err != nil {
		return f.dmaQueueError(err)
	}
	if sequence <= f.dma.completed {
		if sequence == f.dma.completed && d == f.dma.accepted {
			f.dma.status = model.DMAAccepted
			return nil
		}
		return f.rejectDMA(model.DMAInvalid, "reject replay", fmt.Errorf("sequence %d is not newer than accepted sequence %d or repeats it with a changed descriptor: %w", sequence, f.dma.completed, model.ErrAccess))
	}
	if !available {
		f.dma.status = model.DMABusy
		return nil
	}
	if f.memory == nil {
		return f.rejectDMA(model.DMAUnavailable, "copy chunk", fmt.Errorf("attachment has no DMA capability: %w", model.ErrUnsupported))
	}
	data := make([]byte, int(d.length)) // #nosec G115 -- Descriptor validation bounds length to DMAMaxChunk (1 MiB).
	if err := f.memory.Read(d.address, data); err != nil {
		// A failed read may have written a prefix. Discard the entire private
		// buffer: no bytes or completed sequence are committed on failure.
		return f.rejectDMA(model.DMAFault, "copy chunk", err)
	}
	if err := f.board.SendBootDMA(d.session, data); err != nil {
		return f.dmaQueueError(err)
	}
	f.dma.accepted, f.dma.completed, f.dma.status = d, sequence, model.DMAAccepted
	return nil
}
