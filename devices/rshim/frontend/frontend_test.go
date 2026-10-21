// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package frontend

import (
	"errors"
	"github.com/nvidia-dev/vmctl/devices/rshim/model"
	"sync"
	"testing"
)

type notifier struct{ count int }

func (n *notifier) Notify() { n.count++ }

func TestUnsupportedResetIsVisibleAndReportedOnce(t *testing.T) {
	n := &notifier{}
	f := &Frontend{board: model.New("board/host"), notifier: n}
	f.Write(model.ResetControl, model.ResetKey, 8)
	if got := f.Read(model.ResetControl, 8); got != ^uint64(0) {
		t.Fatalf("unsupported reset read %#x", got)
	}
	if err := f.Events(); !errors.Is(err, model.ErrUnsupported) {
		t.Fatal(err)
	}
	if err := f.Events(); err != nil {
		t.Fatal(err)
	}
	if n.count != 1 {
		t.Fatalf("notifications = %d", n.count)
	}
	if got := f.Read(model.Scratchpad1, 4); got != 0xffffffff {
		t.Fatalf("faulted dword read %#x", got)
	}
}

func TestStockDaemonDiscoveryAndMiscRegisterSequence(t *testing.T) {
	f := &Frontend{board: model.New("board/host")}
	if f.Read(model.FabricDimension, 8) == 0 {
		t.Fatal("device unavailable")
	}
	f.Write(model.Scratchpad1, 0, 8)
	f.Write(model.Scratchpad1, 0x5089836482, 8)
	for _, offset := range []uint64{model.Scratchpad1, model.Scratchpad2, model.Scratchpad3, model.Scratchpad6, model.BootControl, model.HostToTileStatus, model.TileToHostStatus, model.Uptime} {
		if f.Read(offset, 8) == ^uint64(0) {
			t.Fatalf("unavailable register %#x", offset)
		}
	}
	for offset := model.OPN; offset < model.OPN+16; offset += 4 {
		if f.Read(offset, 4) != 0 {
			t.Fatalf("invented physical OPN at %#x", offset)
		}
	}
	// Daemon startup fills the host-to-DPU FIFO with network sync headers;
	// three words are reserved by the driver. Without an endpoint, they remain.
	for range 253 {
		f.Write(model.HostToTileData, 0xff00000000000001, 8)
	}
	if f.Read(model.HostToTileStatus, 8) != 253 {
		t.Fatal("FIFO did not retain sync words")
	}
	if err := f.Events(); err != nil {
		t.Fatal(err)
	}
}

func TestReleasedBFBNormalModePreparation(t *testing.T) {
	board := model.New("board/host")
	board.EnableReset()
	f := New(board)
	before := board.Session()
	// Exact DPF 26.4 bfb-install clear_sp2_267 sequence, observed in DMS
	// activation: clear runtime/activate/reset-inhibit bits, then notify SWINT2.
	sp2 := f.Read(model.Scratchpad2, 8)
	f.Write(model.Scratchpad2, sp2&^196, 8)
	f.Write(0x318, 4, 8)
	if err := f.Events(); err != nil {
		t.Fatal(err)
	}
	if f.Read(model.FabricDimension, 8) != 1 || f.Read(model.Scratchpad2, 8) != sp2 || board.Session() != before {
		t.Fatal("normal-mode preparation fabricated state or made the attachment unavailable")
	}
	if f.Read(model.ScratchBufferControl, 8) != 0 {
		t.Fatal("preparation fabricated installation progress")
	}
	f.Write(model.BootControl, 0, 8)
	f.Write(model.WatchdogControl, 0, 8)
	f.Write(model.ResetControl, model.ResetKey, 8)
	request, ok := board.TakeReset()
	if !ok || request.BootMode != 0 || request.Session == before {
		t.Fatal("normal boot request did not reach the lifecycle consumer")
	}
}

func TestWorkerFailureIsReportedOnceDuringConcurrentMMIO(t *testing.T) {
	n := &notifier{}
	f := New(model.New("board/host"))
	f.SetNotifier(n)
	cause := errors.New("worker failed")
	var workers sync.WaitGroup
	workers.Go(func() {
		for range 1000 {
			f.Read(model.Scratchpad1, 8)
			f.Write(model.Scratchpad3, 1, 8)
		}
	})
	workers.Go(func() {
		for range 1000 {
			f.Fail(cause)
		}
	})
	workers.Wait()
	if err := f.Events(); !errors.Is(err, cause) {
		t.Fatal(err)
	}
	if err := f.Events(); err != nil {
		t.Fatal(err)
	}
	if n.count != 1 || f.Read(model.Scratchpad1, 8) != ^uint64(0) {
		t.Fatalf("fault boundary count=%d", n.count)
	}
}
