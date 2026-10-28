// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package frontend

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/nvidia-dev/vmctl/devices/rshim/model"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/pkg/device"
)

type bootMemory struct {
	data       []byte
	reads      int
	failure    error
	duringRead func()
}

func (m *bootMemory) Read(address uint64, destination []byte) error {
	m.reads++
	if address < 0x1000 || address-0x1000 > uint64(len(m.data)) || uint64(len(destination)) > uint64(len(m.data))-(address-0x1000) {
		return fmt.Errorf("unmapped DMA address %#x", address)
	}
	if m.failure != nil {
		copy(destination[:len(destination)/2], m.data[address-0x1000:])
	} else {
		copy(destination, m.data[address-0x1000:])
	}
	if m.duringRead != nil {
		m.duringRead()
	}
	return m.failure
}
func (*bootMemory) Write(uint64, []byte) error { return errors.New("unexpected DMA write") }

func newDMA(t *testing.T, words ...uint64) (*Frontend, *model.Board, *bootMemory) {
	t.Helper()
	b := model.New("dma/host")
	m := &bootMemory{data: make([]byte, len(words)*8)}
	for i, word := range words {
		binary.LittleEndian.PutUint64(m.data[i*8:], word)
	}
	f := New(b)
	f.SetDMA(m)
	return f, b, m
}

func programDMA(f *Frontend, address, length, session uint64) {
	f.Write(model.DMAAddress, address, 8)
	f.Write(model.DMALength, length, 8)
	f.Write(model.DMAExpectedSession, session, 8)
}

func dmaStatus(t *testing.T, f *Frontend, want, completed uint64) {
	t.Helper()
	if got := f.Read(model.DMAStatus, 8); got != want {
		t.Fatalf("DMA status=%d want=%d", got, want)
	}
	if got := f.Read(model.DMACompleted, 8); got != completed {
		t.Fatalf("completed sequence=%d want=%d", got, completed)
	}
	if err := f.Events(); err != nil {
		t.Fatalf("recoverable DMA request faulted stock register interface: %v", err)
	}
}

func drainDMA(t *testing.T, b *model.Board, want ...uint64) {
	t.Helper()
	got := make([]uint64, len(want)+1)
	n, err := b.ReceiveBoot(b.Session(), got)
	if err != nil || !slices.Equal(got[:n], want) {
		t.Fatalf("boot stream=%v want=%v error=%v", got[:n], want, err)
	}
}

func TestDMACapabilityDiscovery(t *testing.T) {
	want := []byte{0, 0, 0, 1, 'R', 'S', 'H', 'M', 0, 0, 0, 0, 0, 0, 0x70, 0,
		0, 1, 0, 0, 0, 0, 0x10, 0, 1, 0, 0, 0, 0, 0, 0, 0}
	for _, size := range []uint32{1, 2, 4} {
		var got []byte
		for offset := uint64(0); offset < 32; offset += uint64(size) {
			value := ReadDMACapability(offset, size)
			for i := uint32(0); i < size; i++ {
				got = append(got, byte(value>>(8*i)))
			}
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("capability width %d=%x", size, got)
		}
	}
	if model.DMAMaxChunk > device.MaxDMATransfer {
		t.Fatal("advertised chunk exceeds native DMA limit")
	}
	for _, access := range []struct {
		offset uint64
		size   uint32
	}{{32, 4}, {31, 2}, {4, 8}, {^uint64(0), 1}, {0, 0}} {
		if got := ReadDMACapability(access.offset, access.size); got != 0 {
			t.Fatalf("invalid capability read returned %#x", got)
		}
	}
}

func TestDMACopiesBeforeAcceptanceAndPreservesMixedFIFOTail(t *testing.T) {
	f, b, memory := newDMA(t, 2, 3, 5, 6)
	f.Write(model.BootFIFOData, 1, 8)
	programDMA(f, 0x1000, 16, b.Session())
	f.Write(model.DMADoorbell, 1, 8)
	dmaStatus(t, f, model.DMAAccepted, 1)
	f.Write(model.BootFIFOData, 4, 8)
	programDMA(f, 0x1010, 16, b.Session())
	f.Write(model.DMADoorbell, 2, 8)
	dmaStatus(t, f, model.DMAAccepted, 2)
	f.Write(model.BootControl, 1, 8)
	f.Write(model.BootFIFOData, 7, 8) // Stock close pads its final word after mode one.
	clear(memory.data)                // Guest may immediately reuse/unmap memory after acceptance.
	if memory.reads != 2 || f.Read(model.BootFIFOCount, 8) != 3 {
		t.Fatal("DMA changed the legacy count or reread guest memory")
	}
	drainDMA(t, b, 1, 2, 3, 4, 5, 6, 7)
	if f.Read(model.BootFIFOCount, 8) != 0 || memory.reads != 2 {
		t.Fatal("draining retained guest-memory dependence or legacy words")
	}
}

func TestDMABackpressureAndExactReplayDoNotReadOrConsume(t *testing.T) {
	f, b, memory := newDMA(t, 10, 11)
	programDMA(f, 0x1000, 16, b.Session())
	for sequence := uint64(1); sequence <= model.DMAQueueChunks; sequence++ {
		f.Write(model.DMADoorbell, sequence, 8)
		dmaStatus(t, f, model.DMAAccepted, sequence)
	}
	// Replay is idempotent even while full, including after its data is drained.
	f.Write(model.DMADoorbell, model.DMAQueueChunks, 8)
	dmaStatus(t, f, model.DMAAccepted, model.DMAQueueChunks)
	f.Write(model.DMADoorbell, model.DMAQueueChunks+1, 8)
	dmaStatus(t, f, model.DMABusy, model.DMAQueueChunks)
	var first [1]uint64
	if n, err := b.ReceiveBoot(b.Session(), first[:]); err != nil || n != 1 || first[0] != 10 {
		t.Fatalf("partial drain=%v %d %v", first, n, err)
	}
	f.Write(model.DMADoorbell, model.DMAQueueChunks+1, 8)
	dmaStatus(t, f, model.DMABusy, model.DMAQueueChunks)
	if memory.reads != model.DMAQueueChunks {
		t.Fatalf("backpressure/replay read guest memory %d times", memory.reads)
	}
	if n, err := b.ReceiveBoot(b.Session(), first[:]); err != nil || n != 1 || first[0] != 11 {
		t.Fatalf("finish first chunk=%v %d %v", first, n, err)
	}
	f.Write(model.DMADoorbell, model.DMAQueueChunks+1, 8)
	dmaStatus(t, f, model.DMAAccepted, model.DMAQueueChunks+1)
	want := make([]uint64, 0, model.DMAQueueChunks*2)
	for range model.DMAQueueChunks {
		want = append(want, 10, 11)
	}
	drainDMA(t, b, want...)
	f.Write(model.DMADoorbell, model.DMAQueueChunks+1, 8)
	dmaStatus(t, f, model.DMAAccepted, model.DMAQueueChunks+1)
	drainDMA(t, b)
	if memory.reads != model.DMAQueueChunks+1 {
		t.Fatal("accepted replay reread guest memory")
	}
}

func TestDMARejectsInvalidDescriptorsAndReorderedSequences(t *testing.T) {
	for _, test := range []struct {
		name                      string
		address, length, sequence uint64
	}{
		{"zero sequence", 0x1000, 8, 0}, {"unaligned address", 0x1001, 8, 1},
		{"zero length", 0x1000, 0, 1}, {"unaligned length", 0x1000, 7, 1},
		{"oversize", 0x1000, model.DMAMaxChunk + 8, 1}, {"overflow", ^uint64(0) - 7, 8, 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			f, b, m := newDMA(t, 123)
			programDMA(f, test.address, test.length, b.Session())
			f.Write(model.DMADoorbell, test.sequence, 8)
			dmaStatus(t, f, model.DMAInvalid, 0)
			if m.reads != 0 {
				t.Fatal("invalid descriptor reached DMA")
			}
			drainDMA(t, b)
		})
	}
	f, b, m := newDMA(t, 1, 2)
	programDMA(f, 0x1000, 8, b.Session())
	f.Write(model.DMADoorbell, 7, 8)
	programDMA(f, 0x1008, 8, b.Session())
	f.Write(model.DMADoorbell, 7, 8)
	dmaStatus(t, f, model.DMAInvalid, 7)
	f.Write(model.DMADoorbell, 6, 8)
	dmaStatus(t, f, model.DMAInvalid, 7)
	if m.reads != 1 {
		t.Fatal("replay read guest memory")
	}
	drainDMA(t, b, 1)
}

func TestDMAReadFailureDiscardsEvenCopiedPrefixAndAllowsRetry(t *testing.T) {
	f, b, m := newDMA(t, 1, 2)
	m.failure = errors.New("DMA page unmapped after prefix copy")
	programDMA(f, 0x1000, 16, b.Session())
	f.Write(model.DMADoorbell, 1, 8)
	dmaStatus(t, f, model.DMAFault, 0)
	drainDMA(t, b)
	m.failure = nil
	f.Write(model.DMADoorbell, 1, 8)
	dmaStatus(t, f, model.DMAAccepted, 1)
	drainDMA(t, b, 1, 2)
}

func TestDMASessionChangeDuringCopyCannotCommit(t *testing.T) {
	f, b, m := newDMA(t, 1)
	programDMA(f, 0x1000, 8, b.Session())
	m.duringRead = b.Disconnect
	f.Write(model.DMADoorbell, 1, 8)
	dmaStatus(t, f, model.DMAStale, 0)
	drainDMA(t, b)
	m.duringRead = nil
	programDMA(f, 0x1000, 8, b.Session())
	f.Write(model.DMADoorbell, 1, 8)
	dmaStatus(t, f, model.DMAAccepted, 1)
	drainDMA(t, b, 1)
}

func TestDMAResetPendingStaleAndFailedLifecycleReset(t *testing.T) {
	f, b, m := newDMA(t, 1)
	b.EnableReset()
	old := b.Session()
	programDMA(f, 0x1000, 8, old)
	f.Write(model.DMADoorbell, 1, 8)
	f.Write(model.ResetControl, model.ResetKey, 8)
	programDMA(f, 0x1000, 8, old)
	f.Write(model.DMADoorbell, 2, 8)
	dmaStatus(t, f, model.DMAStale, 0)
	programDMA(f, 0x1000, 8, b.Session())
	f.Write(model.DMADoorbell, 1, 8)
	dmaStatus(t, f, model.DMAUnavailable, 0)
	request, ok := b.TakeReset()
	if !ok {
		t.Fatal("missing reset request")
	}
	cause := errors.New("DPU poweroff failed")
	if err := b.CompleteReset(request.Session, cause); !errors.Is(err, cause) {
		t.Fatal(err)
	}
	f.Write(model.DMADoorbell, 1, 8)
	dmaStatus(t, f, model.DMAUnavailable, 0)
	if m.reads != 1 {
		t.Fatal("unavailable session reached DMA")
	}
	b.Disconnect()
	programDMA(f, 0x1000, 8, b.Session())
	f.Write(model.DMADoorbell, 1, 8)
	dmaStatus(t, f, model.DMAAccepted, 1)
	drainDMA(t, b, 1) // Old accepted data was invalidated, not replayed.
}

func TestDMAFunctionResetRetainsReplayProtectionAndTerminalFault(t *testing.T) {
	f, b, m := newDMA(t, 1, 2)
	old := b.Session()
	f.Write(model.Scratchpad1, 0x1234, 8)
	programDMA(f, 0x1000, 8, old)
	f.Write(model.DMADoorbell, 1, 8)
	programDMA(f, 0x1008, 8, old) // Staged but not submitted.
	f.ResetDMA()
	dmaStatus(t, f, model.DMAIdle, 1)
	for _, reg := range []uint64{model.DMAAddress, model.DMALength, model.DMAExpectedSession} {
		if f.Read(reg, 8) != 0 {
			t.Fatalf("reset retained register %#x", reg)
		}
	}
	if b.Session() != old || f.Read(model.Scratchpad1, 8) != 0x1234 {
		t.Fatal("function reset changed DPU board state")
	}
	programDMA(f, 0x1000, 8, old)
	f.Write(model.DMADoorbell, 1, 8)
	dmaStatus(t, f, model.DMAAccepted, 1)
	programDMA(f, 0x1008, 8, old)
	f.Write(model.DMADoorbell, 1, 8)
	dmaStatus(t, f, model.DMAInvalid, 1)
	if m.reads != 1 {
		t.Fatal("reset made old sequence replayable")
	}
	drainDMA(t, b, 1)
	cause := errors.New("terminal transport failure")
	f.Fail(cause)
	f.ResetDMA()
	f.Write(model.DMADoorbell, 2, 8)
	if f.Read(model.DMAStatus, 8) != ^uint64(0) || !errors.Is(f.Events(), cause) || m.reads != 1 {
		t.Fatal("function reset bypassed terminal frontend fault")
	}
}

func TestDMARegisterPermissionsAndMissingCapability(t *testing.T) {
	for _, access := range []struct {
		offset uint64
		size   uint32
		read   bool
	}{
		{model.DMAAddress, 4, false}, {model.DMAAddress + 1, 8, false},
		{model.DMACompleted, 8, false}, {model.DMASession, 8, false},
		{model.DMAStatus, 8, false}, {model.DMAMaximum, 8, false},
		{model.DMADoorbell, 4, false}, {model.DMADoorbell, 8, true},
		{model.DMARegisterBase + 0x40, 8, false}, {model.DMAAddress, 4, true},
	} {
		f, b, m := newDMA(t, 1)
		programDMA(f, 0x1000, 8, b.Session())
		if access.read {
			f.Read(access.offset, access.size)
		} else {
			f.Write(access.offset, 1, access.size)
		}
		dmaStatus(t, f, model.DMAInvalid, 0)
		if m.reads != 0 {
			t.Fatal("invalid register access performed DMA")
		}
	}
	f := New(model.New("no-dma"))
	programDMA(f, 0x1000, 8, f.Read(model.DMASession, 8))
	f.Write(model.DMADoorbell, 1, 8)
	dmaStatus(t, f, model.DMAUnavailable, 0)
}

func TestDMAInvalidDescriptorDiagnostic(t *testing.T) {
	f, b, _ := newDMA(t, 1)
	programDMA(f, 0x1000, 8, b.Session())
	err := f.submitDMA(0)
	var detail *diagnostic.Error
	if !errors.Is(err, model.ErrAccess) || !errors.As(err, &detail) || detail.Code != diagnostic.CodeInvalidInput {
		t.Fatalf("lost diagnostic classification: %v", err)
	}
	want := "RShim boot DMA request failed\n" +
		"  operation: validate descriptor\n" +
		"  DMA address: 0x1000\n" +
		"  chunk bytes: 8\n" +
		"  expected DPU session: 1\n" +
		"  current DPU session: 1\n" +
		"  system error: sequence 0 must be nonzero; DMA address and length must be aligned to 8 bytes, non-overflowing, and length within 8..1048576: invalid register access"
	if err.Error() != want {
		t.Fatalf("diagnostic=%q want=%q", err, want)
	}
}
