// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package endpoint

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"net"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/nvidia-dev/vmctl/devices/rshim/model"
)

func TestInstallerLogRequiresCompleteActualStatusLines(t *testing.T) {
	var decoder installerDecoder
	var got []installerRecord
	emit := func(record installerRecord) { got = append(got, record) }
	data := "ordinary console\n[12:34:56] ERROR: disk full\r\n[12:34:57] INFO: Ubuntu installation started\n"
	data += "[99:00:00] INFO: invalid time\n[12:34:57] INFO: binary\x00data\n"
	data += "[12:34:57] INFO: " + strings.Repeat("x", 2000) + "Rebooting...\n"
	data += "shell echo [12:34:57] INFO: Rebooting...\n"
	for _, b := range []byte(data) {
		decoder.feed([]byte{b}, emit)
	}
	want := []installerRecord{{2, "disk full"}, {0, "Ubuntu installation started"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("observations=%+v", got)
	}
	decoder.feed([]byte("[12:34:58] INFO: Rebooting..."), emit)
	if !reflect.DeepEqual(got, want) {
		t.Fatal("incomplete line reported completion")
	}
	decoder.feed([]byte("\n[12:35:00] INFO: login session text\n"), emit)
	want = append(want, installerRecord{0, "Rebooting..."})
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("post-install console became status: %+v", got)
	}
}

func TestInstallerLogRelayPreservesSerialAndErrorSeverity(t *testing.T) {
	board := model.New("test")
	serial, guest := net.Pipe()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- (Transport{Board: board}).run(ctx, serial, board.Session(), true) }()
	defer func() {
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Error(err)
		}
		if err := guest.Close(); err != nil {
			t.Error(err)
		}
	}()
	output := []byte("[12:34:56] ERROR: disk full\r\n")
	written := make(chan error, 1)
	go func() { _, err := guest.Write(output); written <- err }()
	frame := readFrame(t, board)
	if err := <-written; err != nil || !bytes.Equal(frame.Payload, output) {
		t.Fatalf("serial altered: %q, %v", frame.Payload, err)
	}
	deadline := time.Now().Add(time.Second)
	for {
		count, err := board.Read(model.ScratchBufferControl, 8)
		if err != nil {
			t.Fatal(err)
		}
		if count > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("actual installer error was not relayed")
		}
		time.Sleep(time.Millisecond)
	}
	if err := board.Write(model.ScratchBufferControl, 0, 8); err != nil {
		t.Fatal(err)
	}
	header, err := board.Read(model.ScratchBufferData, 8)
	if err != nil || header != 4<<56|2<<48|2 {
		t.Fatalf("error severity lost: %#x, %v", header, err)
	}
	var message [16]byte
	for i := range 2 {
		word, err := board.Read(model.ScratchBufferData, 8)
		if err != nil {
			t.Fatal(err)
		}
		binary.LittleEndian.PutUint64(message[i*8:], word)
	}
	if strings.TrimRight(string(message[:]), "\x00") != "disk full" {
		t.Fatalf("status contents changed: %q", message)
	}
}

func TestInstallerLogRelayCancellationWhileSemaphoreIsHeld(t *testing.T) {
	board := model.New("test")
	if _, err := board.Read(model.Semaphore0, 8); err != nil {
		t.Fatal(err)
	}
	records := make(chan installerRecord, 1)
	records <- installerRecord{0, "observed message"}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- (Transport{Board: board}).relayInstallerLogs(ctx, board.Session(), records) }()
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("log semaphore blocked cancellation")
	}
}
