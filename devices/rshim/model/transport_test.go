// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model_test

import (
	"bytes"
	"errors"
	"testing"

	"github.com/nvidia-dev/vmctl/devices/rshim/model"
	"github.com/nvidia-dev/vmctl/devices/rshim/tmfifo"
)

// This exercises the register/codec boundary, not a guest login. The endpoint
// must recover exact console bytes while Ethernet frames share the same FIFO.
func TestConsoleAndNetworkThroughRegisterFIFOs(t *testing.T) {
	b := model.New("board/host")
	frames := []tmfifo.Frame{
		{Type: tmfifo.Network}, // The stock daemon's startup synchronization.
		{Type: tmfifo.Console, Payload: []byte("debug-user\r")},
		{Type: tmfifo.Network, Payload: bytes.Repeat([]byte{0xab}, 1514)},
		{Type: tmfifo.Console, Payload: []byte("uname -a\r")},
	}
	var d tmfifo.Decoder
	var received []tmfifo.Frame
	// More than one hardware FIFO's worth of console output verifies that
	// accepted prefixes and word padding survive repeated backpressure.
	frames = append(frames, tmfifo.Frame{Type: tmfifo.Console, Payload: bytes.Repeat([]byte("boot output\r\n"), 300)})
	for _, frame := range frames {
		words, err := tmfifo.Encode(frame)
		if err != nil {
			t.Fatal(err)
		}
		for len(words) > 0 {
			count := min(len(words), model.TMWords)
			for _, word := range words[:count] {
				if err := b.Write(model.HostToTileData, word, 8); err != nil {
					t.Fatal(err)
				}
			}
			words = words[count:]
			var chunk [19]uint64
			for {
				n, err := b.ReceiveHost(b.Session(), chunk[:])
				if err != nil {
					t.Fatal(err)
				}
				if n == 0 {
					break
				}
				for _, word := range chunk[:n] {
					got, err := d.Feed(word)
					if err != nil {
						t.Fatal(err)
					}
					if got != nil {
						received = append(received, *got)
					}
				}
			}
		}
	}
	if len(received) != len(frames) {
		t.Fatalf("received %d frames, want %d", len(received), len(frames))
	}
	for i, got := range received {
		if got.Type != frames[i].Type || !bytes.Equal(got.Payload, frames[i].Payload) {
			t.Fatalf("host frame %d corrupted", i)
		}
	}

	d.Reset()
	words, err := tmfifo.Encode(frames[len(frames)-1])
	if err != nil {
		t.Fatal(err)
	}
	var reply *tmfifo.Frame
	for len(words) > 0 {
		n, err := b.SendDPU(b.Session(), words)
		if err != nil && !errors.Is(err, model.ErrFull) {
			t.Fatal(err)
		}
		words = words[n:]
		for range n {
			word, err := b.Read(model.TileToHostData, 8)
			if err != nil {
				t.Fatal(err)
			}
			got, err := d.Feed(word)
			if err != nil {
				t.Fatal(err)
			}
			if got != nil {
				reply = got
			}
		}
	}
	if reply == nil || reply.Type != tmfifo.Console || !bytes.Equal(reply.Payload, frames[len(frames)-1].Payload) {
		t.Fatal("DPU console reply corrupted")
	}
}

func TestResetRejectsPreviousConsoleSession(t *testing.T) {
	b := model.New("board/host")
	session := b.Session()
	words, err := tmfifo.Encode(tmfifo.Frame{Type: tmfifo.Console, Payload: []byte("old login prompt")})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.SendDPU(session, words[:1]); err != nil {
		t.Fatal(err)
	}
	b.Disconnect()
	if _, err := b.SendDPU(session, words[1:]); !errors.Is(err, model.ErrStale) {
		t.Fatalf("old console bytes accepted: %v", err)
	}
	count, err := b.Read(model.TileToHostStatus, 8)
	if err != nil || count != 0 {
		t.Fatalf("stale prompt survived disconnect: %d, %v", count, err)
	}
}
