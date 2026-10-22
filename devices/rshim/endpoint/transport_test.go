// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package endpoint

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/nvidia-dev/vmctl/devices/rshim/model"
	"github.com/nvidia-dev/vmctl/devices/rshim/tmfifo"
)

func writeFrame(t *testing.T, b *model.Board, frame tmfifo.Frame) {
	t.Helper()
	words, err := tmfifo.Encode(frame)
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for _, word := range words {
		for {
			count, err := b.Read(model.HostToTileStatus, 8)
			if err != nil {
				t.Fatal(err)
			}
			if count < model.TMWords {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("host FIFO never drained")
			}
			time.Sleep(time.Millisecond)
		}
		if err := b.Write(model.HostToTileData, word, 8); err != nil {
			t.Fatal(err)
		}
	}
}
func readFrame(t *testing.T, b *model.Board) tmfifo.Frame {
	t.Helper()
	var d tmfifo.Decoder
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		count, err := b.Read(model.TileToHostStatus, 8)
		if err != nil {
			t.Fatal(err)
		}
		if count == 0 {
			time.Sleep(time.Millisecond)
			continue
		}
		word, err := b.Read(model.TileToHostData, 8)
		if err != nil {
			t.Fatal(err)
		}
		frame, err := d.Feed(word)
		if err != nil {
			t.Fatal(err)
		}
		if frame != nil {
			return *frame
		}
	}
	t.Fatal("no complete DPU frame")
	return tmfifo.Frame{}
}

type packetNetwork struct {
	mu      sync.Mutex
	blocked bool
	tx      [][]byte
	rx      chan []byte
	errors  chan error
}

func (n *packetNetwork) TryTransmit(p []byte) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.blocked {
		return false
	}
	n.tx = append(n.tx, append([]byte(nil), p...))
	return true
}
func (n *packetNetwork) TryReceive() ([]byte, bool) {
	select {
	case p := <-n.rx:
		return p, true
	default:
		return nil, false
	}
}
func (n *packetNetwork) Errors() <-chan error { return n.errors }
func (n *packetNetwork) Reset()               {}

func TestTransportSerialAndEthernetWithBackpressure(t *testing.T) {
	b := model.New("test")
	serial, guest := net.Pipe()
	ctx, cancel := context.WithCancel(t.Context())
	network := &packetNetwork{rx: make(chan []byte, 1), errors: make(chan error, 1), blocked: true}
	done := make(chan error, 1)
	go func() {
		done <- (Transport{Board: b, Network: network, MAC: [6]byte{2, 0, 0, 0, 0, 1}}).Run(ctx, serial, b.Session())
	}()
	defer func() {
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Error(err)
		}
		if err := guest.Close(); err != nil {
			t.Error(err)
		}
	}()
	// A large console frame crosses multiple FIFO windows without truncation.
	input := bytes.Repeat([]byte("console\x00"), 700)
	sent := make(chan error, 1)
	go func() {
		got := make([]byte, len(input))
		_, err := io.ReadFull(guest, got)
		if err == nil && !bytes.Equal(got, input) {
			err = errors.New("input mismatch")
		}
		sent <- err
	}()
	writeFrame(t, b, tmfifo.Frame{Type: tmfifo.Console, Payload: input})
	if err := <-sent; err != nil {
		t.Fatal(err)
	}
	output := bytes.Repeat([]byte("output"), 350)
	go func() { _, err := guest.Write(output); sent <- err }()
	var got []byte
	for len(got) < len(output) {
		frame := readFrame(t, b)
		if frame.Type != tmfifo.Console {
			t.Fatalf("type=%d", frame.Type)
		}
		got = append(got, frame.Payload...)
	}
	if err := <-sent; err != nil || !bytes.Equal(got, output) {
		t.Fatalf("output mismatch: %v", err)
	}
	packet := bytes.Repeat([]byte{0xab}, 1500)
	writeFrame(t, b, tmfifo.Frame{Type: tmfifo.Network, Payload: packet})
	network.mu.Lock()
	if len(network.tx) != 0 {
		t.Fatal("transmitted through backpressure")
	}
	network.blocked = false
	network.mu.Unlock()
	deadline := time.Now().Add(3 * time.Second)
	for {
		network.mu.Lock()
		ready := len(network.tx) == 1
		if ready && !bytes.Equal(network.tx[0], packet) {
			t.Fatal("packet corrupted")
		}
		network.mu.Unlock()
		if ready {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("packet lost under backpressure")
		}
		time.Sleep(time.Millisecond)
	}
	network.rx <- packet
	frame := readFrame(t, b)
	if frame.Type != tmfifo.Network || !bytes.Equal(frame.Payload, packet) {
		t.Fatal("return packet corrupted")
	}
	writeFrame(t, b, tmfifo.Frame{Type: tmfifo.ControlRequest})
	for _, kind := range []byte{tmfifo.MACFirst, tmfifo.MACLast, tmfifo.VLAN, tmfifo.PXE} {
		if frame := readFrame(t, b); frame.Type != kind {
			t.Fatalf("control=%+v", frame)
		}
	}
}

func TestTransportCancellationInterruptsBlockedSerialInput(t *testing.T) {
	b := model.New("test")
	serial, guest := net.Pipe()
	defer func() {
		if err := guest.Close(); err != nil {
			t.Error(err)
		}
	}()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- (Transport{Board: b}).Run(ctx, serial, b.Session()) }()
	writeFrame(t, b, tmfifo.Frame{Type: tmfifo.Console, Payload: []byte("unread input")})
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("blocked serial input prevented cancellation")
	}
}

func TestEmptyConsoleFrameDoesNotBlockControlResponses(t *testing.T) {
	b := model.New("test")
	serial, guest := net.Pipe()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- (Transport{Board: b}).Run(ctx, serial, b.Session()) }()
	defer func() {
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Error(err)
		}
		if err := guest.Close(); err != nil {
			t.Error(err)
		}
	}()
	writeFrame(t, b, tmfifo.Frame{Type: tmfifo.Console})
	writeFrame(t, b, tmfifo.Frame{Type: tmfifo.ControlRequest})
	if frame := readFrame(t, b); frame.Type != tmfifo.MACFirst {
		t.Fatalf("control response=%+v", frame)
	}
}

func TestUnattendedConsoleDoesNotBlockGuestAndRetainsNewestOutput(t *testing.T) {
	b := model.New("test")
	serial, guest := net.Pipe()
	ctx, cancel := context.WithCancel(t.Context())
	warnings := make(chan error, 1)
	done := make(chan error, 1)
	go func() {
		done <- (Transport{Board: b, Warn: func(err error) {
			select {
			case warnings <- err:
			default:
			}
		}}).Run(ctx, serial, b.Session())
	}()
	defer func() {
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Error(err)
		}
		if err := guest.Close(); err != nil {
			t.Error(err)
		}
	}()
	// No host FIFO reads while the guest emits more than every bounded queue.
	// A real QEMU PL011 write holds its main lock: blocking it also blocks QMP.
	marker := []byte("\r\nLATEST LOGIN PROMPT\r\n")
	output := append(bytes.Repeat([]byte{'x'}, 2<<20), marker...)
	if err := guest.SetWriteDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if n, err := guest.Write(output); err != nil || n != len(output) {
		t.Fatalf("absent host reader blocked guest UART after %d bytes: %v", n, err)
	}
	select {
	case err := <-warnings:
		if !errors.Is(err, model.ErrFull) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("console overrun was not reported")
	}
	// Reopening the console must expose the current prompt with valid framing.
	var received []byte
	for !bytes.Contains(received, marker) {
		frame := readFrame(t, b)
		if frame.Type != tmfifo.Console {
			t.Fatalf("unexpected frame type %d", frame.Type)
		}
		received = append(received, frame.Payload...)
		if len(received) > 70<<10 {
			t.Fatal("unattended console retained an unbounded backlog")
		}
	}
	writeFrame(t, b, tmfifo.Frame{Type: tmfifo.ControlRequest})
	if frame := readFrame(t, b); frame.Type != tmfifo.MACFirst {
		t.Fatalf("console overflow damaged control response: %+v", frame)
	}
}

func TestConsoleBacklogCapacityDoesNotDependOnUARTReadSize(t *testing.T) {
	b := model.New("test")
	serial, guest := net.Pipe()
	ctx, cancel := context.WithCancel(t.Context())
	warnings := make(chan error, 1)
	done := make(chan error, 1)
	go func() {
		done <- (Transport{Board: b, Warn: func(err error) {
			select {
			case warnings <- err:
			default:
			}
		}}).Run(ctx, serial, b.Session())
	}()
	defer func() {
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Error(err)
		}
		if err := guest.Close(); err != nil {
			t.Error(err)
		}
	}()
	output := bytes.Repeat([]byte("serial diagnostic output\r\n"), 512)
	if err := guest.SetWriteDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	// QEMU can deliver a UART byte per socket read. A count of read frames
	// must not turn the documented 64 KiB backlog into just 64 bytes.
	for i := range output {
		if _, err := guest.Write(output[i : i+1]); err != nil {
			t.Fatal(err)
		}
	}
	select {
	case err := <-warnings:
		t.Fatalf("console dropped a burst smaller than 64 KiB: %v", err)
	default:
	}
	var received []byte
	for len(received) < len(output) {
		frame := readFrame(t, b)
		if frame.Type != tmfifo.Console {
			t.Fatalf("unexpected frame type %d", frame.Type)
		}
		received = append(received, frame.Payload...)
	}
	if !bytes.Equal(received, output) {
		t.Fatal("fragmented UART output was lost or reordered")
	}
}
