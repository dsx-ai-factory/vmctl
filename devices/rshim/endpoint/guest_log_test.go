// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package endpoint

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"net"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/nvidia-dev/vmctl/devices/rshim/model"
)

func TestGuestLogFramingBoundsAndRecovery(t *testing.T) {
	var decoder guestLogDecoder
	var got []installerRecord
	var warnings []error
	emit := func(record installerRecord) { got = append(got, record) }
	warn := func(err error) { warnings = append(warnings, err) }
	encode := func(level, text string) string {
		return guestLogPrefix + level + ";" + base64.StdEncoding.EncodeToString([]byte(text)) + "\x07"
	}
	input := "ordinary Linux up\n\x1b]0;terminal title\x07" +
		encode("0", "") + encode("4", "bad severity") + encode("2", "binary\x00message") +
		guestLogPrefix + "0;invalid!\x07" + encode("0", strings.Repeat("x", 901)) +
		guestLogPrefix + "0;partial" + encode("2", "disk full") +
		encode("0", strings.Repeat("x", 900))
	for _, b := range []byte(input) {
		decoder.feed([]byte{b}, emit, warn)
		if len(decoder.frame) > guestLogLimit {
			t.Fatal("guest log exceeded its bounded buffer")
		}
	}
	want := []installerRecord{{2, "disk full"}, {0, strings.Repeat("x", 900)}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("guest records=%+v", got)
	}
	if len(warnings) != 5 {
		t.Fatalf("malformed frames produced %d warnings, want 5: %v", len(warnings), warnings)
	}
	wantWarnings := []string{
		"RShim guest log rejected: message must contain 1 through 900 bytes",
		"RShim guest log rejected: severity must be 0 through 3",
		"RShim guest log rejected: message must contain printable ASCII bytes",
		"RShim guest log rejected: message is not canonical base64\n  system error: illegal base64 data at input byte 7",
		"RShim guest log rejected: frame exceeded its size limit or contained a control byte",
	}
	for i, warning := range warnings {
		if warning.Error() != wantWarnings[i] {
			t.Errorf("warning %d: got %q, want %q", i, warning, wantWarnings[i])
		}
	}
	var corrupt base64.CorruptInputError
	if !errors.As(warnings[3], &corrupt) || corrupt != 7 {
		t.Fatalf("base64 failure lost its cause: %v", warnings[3])
	}
	// Partial frames cannot publish status, even across arbitrary read splits.
	decoder.feed([]byte(guestLogPrefix+"0;TGludXggdXA="), emit, warn)
	if !reflect.DeepEqual(got, want) {
		t.Fatal("unterminated frame published status")
	}
	decoder.feed([]byte("\x07"), emit, warn)
	want = append(want, installerRecord{0, "Linux up"})
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("completed frame lost: %+v", got)
	}
}

func TestGuestBootLogReachesScratchBufferWithoutInstallerSession(t *testing.T) {
	board := model.New("test")
	serial, guest := net.Pipe()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- (Transport{Board: board}).Run(ctx, serial, board.Session()) }()
	defer func() {
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Error(err)
		}
		if err := guest.Close(); err != nil {
			t.Error(err)
		}
	}()
	// The guest transport is explicit. Ordinary console text and echoed shell
	// escape sequences must not become boot completion observations.
	output := []byte("Linux up\nprintf '\\033]777;vmctl-rshim;0;TGludXggdXA=\\007'\n" +
		"\x1b]777;vmctl-rshim;0;TGludXggdXA=\x07\n")
	written := make(chan error, 1)
	go func() { _, err := guest.Write(output); written <- err }()
	var received []byte
	for len(received) < len(output) {
		received = append(received, readFrame(t, board).Payload...)
	}
	if err := <-written; err != nil || !bytes.Equal(received, output) {
		t.Fatalf("serial altered: %q, %v", received, err)
	}
	deadline := time.Now().Add(time.Second)
	for {
		count, err := board.Read(model.ScratchBufferControl, 8)
		if err != nil {
			t.Fatal(err)
		}
		if count > 0 {
			if count != 3 {
				t.Fatalf("unexpected log words: %d", count)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("actual guest boot notification was not relayed")
		}
		time.Sleep(time.Millisecond)
	}
	if err := board.Write(model.ScratchBufferControl, 0, 8); err != nil {
		t.Fatal(err)
	}
	header, err := board.Read(model.ScratchBufferData, 8)
	if err != nil || header != 4<<56|2<<48 {
		t.Fatalf("guest log header=%#x, error=%v", header, err)
	}
	var message [16]byte
	for i := range 2 {
		word, err := board.Read(model.ScratchBufferData, 8)
		if err != nil {
			t.Fatal(err)
		}
		binary.LittleEndian.PutUint64(message[i*8:], word)
	}
	if strings.TrimRight(string(message[:]), "\x00") != "Linux up" {
		t.Fatalf("guest log contents changed: %q", message)
	}
}
