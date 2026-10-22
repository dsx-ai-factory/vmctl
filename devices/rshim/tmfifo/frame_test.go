// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package tmfifo

import (
	"bytes"
	"encoding/binary"
	"errors"
	"reflect"
	"testing"
)

func TestConsoleWireBytes(t *testing.T) {
	words, err := Encode(Frame{Type: Console, Payload: []byte("login: ")})
	if err != nil {
		t.Fatal(err)
	}
	var wire [16]byte
	for i, word := range words {
		binary.LittleEndian.PutUint64(wire[i*8:], word)
	}
	want := []byte{3, 0, 7, 0, 0, 0, 0, 0xf6, 'l', 'o', 'g', 'i', 'n', ':', ' ', 0}
	if !bytes.Equal(wire[:], want) {
		t.Fatalf("wire=%x, want=%x", wire, want)
	}
}

func TestInterleavedFramesAndPadding(t *testing.T) {
	frames := []Frame{{Type: Network}, {Type: Console, Payload: []byte("a")}, {Type: MACFirst, Control: [4]byte{2, 1, 2}},
		{Type: Network, Payload: bytes.Repeat([]byte{0xab}, 1514)}, {Type: Console, Payload: []byte("password: ")}}
	var d Decoder
	for _, want := range frames {
		words, err := Encode(want)
		if err != nil {
			t.Fatal(err)
		}
		for i, word := range words {
			got, err := d.Feed(word)
			if err != nil {
				t.Fatal(err)
			}
			if i < len(words)-1 {
				if got != nil {
					t.Fatal("completed frame before all words arrived")
				}
				continue
			}
			if got == nil || got.Type != want.Type || got.Control != want.Control || !bytes.Equal(got.Payload, want.Payload) {
				t.Fatalf("decoded=%+v want=%+v", got, want)
			}
		}
	}
}

func TestLegacyChecksumAndMalformedHeaders(t *testing.T) {
	var d Decoder
	// Linux/older rshim send a zero checksum. A zero-length network header
	// is also the daemon's FIFO synchronization word.
	frame, err := d.Feed(1)
	if err != nil || frame == nil || frame.Type != Network {
		t.Fatalf("legacy sync = %+v, %v", frame, err)
	}
	for _, header := range []uint64{2, uint64(Console) | 1<<56, uint64(MACFirst) | 1<<16} {
		d.Reset()
		if _, err := d.Feed(header); !errors.Is(err, ErrFrame) {
			t.Fatalf("header %#x: %v", header, err)
		}
		if _, err := d.Feed(1); !errors.Is(err, ErrFrame) {
			t.Fatal("malformed stream resumed without reset")
		}
	}
}

func TestPayloadBoundsAndReset(t *testing.T) {
	if _, err := Encode(Frame{Type: Network, Payload: make([]byte, MaxPayload+1)}); !errors.Is(err, ErrFrame) {
		t.Fatal(err)
	}
	words, err := Encode(Frame{Type: Console, Payload: bytes.Repeat([]byte{'x'}, MaxPayload)})
	if err != nil {
		t.Fatal(err)
	}
	var d Decoder
	if frame, err := d.Feed(words[0]); frame != nil || err != nil {
		t.Fatalf("header = %+v, %v", frame, err)
	}
	d.Reset()
	var got *Frame
	for _, word := range words {
		got, err = d.Feed(word)
		if err != nil {
			t.Fatal(err)
		}
	}
	if got == nil || !reflect.DeepEqual(got.Payload, bytes.Repeat([]byte{'x'}, MaxPayload)) {
		t.Fatal("maximum payload did not round trip")
	}
}

func FuzzDecoder(f *testing.F) {
	f.Add([]byte{3, 0, 1, 0, 0, 0, 0, 0xfc, 'x', 0, 0, 0, 0, 0, 0, 0})
	f.Fuzz(func(t *testing.T, data []byte) {
		var d Decoder
		for len(data) >= 8 {
			frame, err := d.Feed(binary.LittleEndian.Uint64(data))
			data = data[8:]
			if err != nil {
				return
			}
			if frame != nil && len(frame.Payload) > MaxPayload {
				t.Fatal("unbounded payload")
			}
		}
	})
}
