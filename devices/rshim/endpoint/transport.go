// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package endpoint connects bounded TMFIFO queues to managed serial and Ethernet.
package endpoint

import (
	"context"
	"errors"
	"io"
	"log"
	"time"

	"github.com/nvidia-dev/vmctl/devices/rshim/model"
	"github.com/nvidia-dev/vmctl/devices/rshim/tmfifo"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/pkg/device"
)

func failure(summary string, cause error) error {
	return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: summary, Cause: cause}
}

// Transport preserves Ethernet/control frames under backpressure. Serial
// output retains the newest bounded backlog: an absent host reader must not
// block QEMU's UART and thereby freeze the guest and its power-control monitor.
type Transport struct {
	Board   *model.Board
	Network device.PacketNetwork
	MAC     [6]byte
	Warn    func(error)
	FS      device.FileSystem
}

func (t Transport) Run(ctx context.Context, console io.ReadWriteCloser, session uint64) (returnErr error) {
	return t.run(ctx, console, session, false)
}

func (t Transport) run(ctx context.Context, console io.ReadWriteCloser, session uint64, installerLogs bool) (returnErr error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	closed := make(chan error, 1)
	stop := context.AfterFunc(ctx, func() { closed <- console.Close() })
	defer func() {
		cancel()
		if stop() {
			returnErr = errors.Join(returnErr, console.Close())
		} else {
			returnErr = errors.Join(returnErr, <-closed)
		}
	}()
	frames := make(chan tmfifo.Frame, 8)
	consoleOutput := newConsoleBuffer()
	records := make(chan installerRecord, 32)
	workers := []func() error{
		func() error { return t.receiveHost(ctx, console, session, frames) },
		func() error {
			buf := make([]byte, 1024)
			var decoder installerDecoder
			var guestLogs guestLogDecoder
			overflowWarned := false
			consoleOverflowWarned := false
			emitLog := func(record installerRecord) {
				select {
				case records <- record:
					overflowWarned = false
				default:
					if !overflowWarned {
						t.warn(failure("RShim status dropped because its bounded log queue is full", model.ErrFull))
						overflowWarned = true
					}
				}
			}
			for {
				n, err := console.Read(buf)
				if n > 0 {
					guestLogs.feed(buf[:n], emitLog, t.warn)
					if installerLogs {
						decoder.feed(buf[:n], emitLog)
					}
					if consoleOutput.write(buf[:n]) > 0 && !consoleOverflowWarned {
						t.warn(failure("RShim console output overran its bounded buffer; oldest unread bytes dropped", model.ErrFull))
						consoleOverflowWarned = true
					}
				}
				if err != nil {
					return failure("RShim DPU serial output ended", err)
				}
			}
		},
		func() error { return t.sendHost(ctx, session, frames, consoleOutput) },
		func() error { return t.relayInstallerLogs(ctx, session, records) },
	}
	results := make(chan error, len(workers))
	for _, work := range workers {
		go func() {
			err := work()
			if ctx.Err() != nil {
				err = ctx.Err()
			}
			results <- err
		}()
	}
	returnErr = <-results
	cancel()
	for range len(workers) - 1 {
		err := <-results
		if err != nil && !errors.Is(err, context.Canceled) {
			returnErr = errors.Join(returnErr, err)
		}
	}
	return returnErr
}

func (t Transport) receiveHost(ctx context.Context, console io.Writer, session uint64, frames chan<- tmfifo.Frame) error {
	var decoder tmfifo.Decoder
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	var word [1]uint64
	missingNetworkReported := false
	enqueue := func(frame tmfifo.Frame) error {
		select {
		case frames <- frame:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, err := t.Board.ReceiveHost(session, word[:])
		if err != nil {
			return err
		}
		if n == 0 {
			select {
			case <-tick.C:
				continue
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		frame, err := decoder.Feed(word[0])
		if err != nil {
			return err
		}
		if frame == nil {
			continue
		}
		switch frame.Type {
		case tmfifo.Console:
			if len(frame.Payload) == 0 {
				continue
			}
			n, err := console.Write(frame.Payload)
			if err != nil {
				return failure("RShim DPU serial input failed", err)
			}
			if n != len(frame.Payload) {
				return failure("RShim DPU serial input failed", io.ErrShortWrite)
			}
		case tmfifo.Network:
			if len(frame.Payload) == 0 {
				continue
			} // Stock daemon synchronization header.
			if len(frame.Payload) < 14 {
				return failure("RShim Ethernet frame is shorter than its header", tmfifo.ErrFrame)
			}
			if t.Network == nil {
				if !missingNetworkReported {
					t.warn(failure("RShim Ethernet packet dropped because no managed network is bound", nil))
					missingNetworkReported = true
				}
				continue // An explicitly disconnected Ethernet port; serial remains usable.
			}
			for !t.Network.TryTransmit(frame.Payload) {
				select {
				case <-tick.C:
				case err := <-t.Network.Errors():
					return err
				case <-ctx.Done():
					return ctx.Err()
				}
			}
		case tmfifo.ControlRequest:
			first := tmfifo.Frame{Type: tmfifo.MACFirst}
			copy(first.Control[:3], t.MAC[:3])
			last := tmfifo.Frame{Type: tmfifo.MACLast}
			copy(last.Control[:3], t.MAC[3:])
			for _, response := range []tmfifo.Frame{first, last, {Type: tmfifo.VLAN}, {Type: tmfifo.PXE}} {
				if err := enqueue(response); err != nil {
					return err
				}
			}
		default:
			return failure("RShim peer configuration writes are not implemented", model.ErrUnsupported)
		}
	}
}

func (t Transport) sendHost(ctx context.Context, session uint64, frames <-chan tmfifo.Frame, consoleOutput *consoleBuffer) error {
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	var networkErrors <-chan error
	if t.Network != nil {
		networkErrors = t.Network.Errors()
	}
	send := func(frame tmfifo.Frame) error {
		words, err := tmfifo.Encode(frame)
		if err != nil {
			return err
		}
		for len(words) > 0 {
			n, err := t.Board.SendDPU(session, words)
			words = words[n:]
			if err != nil && !errors.Is(err, model.ErrFull) {
				return err
			}
			if len(words) > 0 {
				select {
				case <-tick.C:
				case <-ctx.Done():
					return ctx.Err()
				}
			}
		}
		return nil
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-networkErrors:
			return err
		case frame := <-frames:
			if err := send(frame); err != nil {
				return err
			}
		case <-consoleOutput.ready:
			payload := consoleOutput.read()
			if len(payload) == 0 {
				continue
			}
			if err := send(tmfifo.Frame{Type: tmfifo.Console, Payload: payload}); err != nil {
				return err
			}
		case <-tick.C:
			if t.Network != nil {
				if packet, ok := t.Network.TryReceive(); ok {
					if err := send(tmfifo.Frame{Type: tmfifo.Network, Payload: packet}); err != nil {
						return err
					}
				}
			}
		}
	}
}

func (t Transport) warn(err error) {
	if err == nil {
		return
	}
	if t.Warn != nil {
		t.Warn(err)
	} else {
		log.Printf("rshim: %v", err)
	}
}
