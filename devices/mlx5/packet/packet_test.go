// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package packet

import (
	"bytes"
	"encoding/binary"
	"github.com/nvidia-dev/vmctl/pkg/device"
	"testing"
)

type peers struct {
	members []device.PeerInfo
	rx, tx  []device.Message
	result  device.SendResult
}

func (p *peers) List() []device.PeerInfo { return p.members }
func (p *peers) TrySend(id device.PeerID, b []byte) device.SendResult {
	if len(b) == 0 || len(b) > device.MaxMessageSize {
		return device.SendInvalid
	}
	if p.result == device.SendQueued {
		p.tx = append(p.tx, device.Message{From: id, Data: bytes.Clone(b)})
	}
	return p.result
}
func (p *peers) TryReceive() (device.Message, bool) {
	if len(p.rx) == 0 {
		return device.Message{}, false
	}
	m := p.rx[0]
	p.rx = p.rx[1:]
	return m, true
}

func TestRouterKeepsControlAndPacketsIndependent(t *testing.T) {
	raw := &peers{rx: []device.Message{{From: "server", Data: encode(0, make([]byte, 60))}, {From: "server", Data: make([]byte, 32)}}}
	router := NewRouter(raw)
	control, ok := router.Control().TryReceive()
	if !ok || len(control.Data) != 32 {
		t.Fatal("control lost behind packet")
	}
	frame, ok := router.Packets().TryReceive()
	if !ok || len(frame.Data) != 76 {
		t.Fatal("control consumed packet")
	}
	if _, ok := router.Control().TryReceive(); ok {
		t.Fatal("duplicate control")
	}
}

func TestClientOnlyAcceptsAuthenticatedServerAndOwnFunction(t *testing.T) {
	raw := &peers{members: []device.PeerInfo{{ID: "s", Port: "server"}, {ID: "d", Port: "dpu"}}, result: device.SendQueued}
	client := NewClient(raw, 0)
	frame := make([]byte, 60)
	frame[0] = 2
	raw.rx = []device.Message{{From: "d", Data: encode(0, frame)}, {From: "s", Data: encode(1, frame)}, {From: "s", Data: encode(0, frame)}}
	got, ok := client.TryReceive()
	if !ok || !bytes.Equal(got, frame) {
		t.Fatal("server frame missing")
	}
	if !client.TryTransmit(frame) || len(raw.tx) != 1 || raw.tx[0].From != "s" {
		t.Fatal("packet did not go exclusively to server")
	}
	if client.TryTransmit(make([]byte, MaxFrame+1)) {
		t.Fatal("oversized packet accepted")
	}
}

func TestPacketBARAuthenticatedOriginAndBackpressure(t *testing.T) {
	frame := make([]byte, 60)
	for i := range frame {
		frame[i] = byte(i)
	}
	raw := &peers{members: []device.PeerInfo{{ID: "h", Port: "host"}, {ID: "d", Port: "dpu"}}, rx: []device.Message{{From: "unknown", Data: encode(0, frame)}, {From: "h", Data: encode(2, frame)}}, result: device.SendFull}
	bar := NewBAR(raw)
	if bar.Read(RXLength, 8) != 60 || bar.Read(RXOrigin, 8) != 1<<16|2 || bar.Read(RXData, 8) != binary.LittleEndian.Uint64(frame[:8]) {
		t.Fatal("packet origin/payload")
	}
	bar.Write(RXOrigin, 2<<16, 8)
	if bar.Read(RXOrigin, 8) != 1<<16|2 {
		t.Fatal("guest changed authenticated origin")
	}
	for offset := uint64(0); offset < 64; offset += 8 {
		bar.Write(TXData+offset, 0xaabbccdd, 8)
	}
	bar.Write(TXLength, 60, 8)
	bar.Write(TXDestination, 2<<16, 8)
	bar.Write(TXSubmit, 1, 8)
	if bar.Read(TXResult, 8) != uint64(device.SendFull) || len(raw.tx) != 0 {
		t.Fatal("ignored backpressure")
	}
	raw.result = device.SendQueued
	bar.Write(TXSubmit, 1, 8)
	if len(raw.tx) != 1 || raw.tx[0].From != "d" {
		t.Fatal("wrong packet destination")
	}
	bar.Write(RXAck, 1, 8)
	if bar.Read(RXLength, 8) != 0 {
		t.Fatal("ack did not release RX")
	}
	for _, offset := range []uint64{^uint64(0), ^uint64(0) - 7, BARSize, BARSize - 1} {
		bar.Write(offset, 1, 8)
		if bar.Read(offset, 8) != 0 {
			t.Fatal("out-of-range access")
		}
	}
	bar.Reset()
	if bar.Read(RXOrigin, 8) != 0 {
		t.Fatal("reset retained packet")
	}
}

func TestPacketBARRecognizesDPUBOrigin(t *testing.T) {
	frame := make([]byte, 60)
	for i := range frame {
		frame[i] = byte(i)
	}
	raw := &peers{members: []device.PeerInfo{{ID: "h", Port: "host"}, {ID: "b", Port: "dpu-b"}}, rx: []device.Message{{From: "b", Data: encode(0, frame)}}, result: device.SendQueued}
	bar := NewBAR(raw)
	if bar.Read(RXLength, 8) != 60 || bar.Read(RXOrigin, 8) != 3<<16 {
		t.Fatal("dpu-b origin not recognized")
	}
	for offset := uint64(0); offset < 64; offset += 8 {
		bar.Write(TXData+offset, 0xaabbccdd, 8)
	}
	bar.Write(TXLength, 60, 8)
	bar.Write(TXDestination, 3<<16, 8)
	bar.Write(TXSubmit, 1, 8)
	if len(raw.tx) != 1 || raw.tx[0].From != "b" {
		t.Fatal("wrong packet destination for dpu-b")
	}
}

func TestFrameValidation(t *testing.T) {
	valid := encode(0, make([]byte, 60))
	for _, change := range []func([]byte){func(b []byte) { b[0] = 0 }, func(b []byte) { b[10]-- }, func(b []byte) { b[12] = 1 }, func(b []byte) { b[9] = 255 }} {
		bad := bytes.Clone(valid)
		change(bad)
		if _, _, ok := decode(bad); ok {
			t.Fatal("malformed packet accepted")
		}
	}
}

func TestFunctionMultiplexerPreservesSiblingFramesAndTeardownIsolation(t *testing.T) {
	raw := &peers{members: []device.PeerInfo{{ID: "s", Port: "server"}}, result: device.SendQueued}
	functions := NewFunctions(raw)
	pf, err := functions.Open(0)
	if err != nil {
		t.Fatal(err)
	}
	vf, err := functions.Open(1)
	if err != nil {
		t.Fatal(err)
	}
	first, second := bytes.Repeat([]byte{1}, 60), bytes.Repeat([]byte{2}, 60)
	raw.rx = []device.Message{{From: "s", Data: encode(1, first)}, {From: "s", Data: encode(0, second)}}
	if frame, ok := pf.TryReceive(); !ok || !bytes.Equal(frame, second) {
		t.Fatal("PF receive")
	}
	if frame, ok := vf.TryReceive(); !ok || !bytes.Equal(frame, first) {
		t.Fatal("PF consumed sibling frame")
	}
	raw.rx = []device.Message{{From: "s", Data: encode(1, first)}}
	if _, ok := pf.TryReceive(); ok {
		t.Fatal("PF received VF packet")
	}
	vf.Close()
	replacement, err := functions.Open(1)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := replacement.TryReceive(); ok || vf.TryTransmit(first) {
		t.Fatal("closed VF leaked queued data")
	}
	if !pf.TryTransmit(second) {
		t.Fatal("VF close disconnected PF")
	}
	if _, err := functions.Open(0); err == nil || err.Error() != "Device packet function is unavailable or already open" {
		t.Fatalf("duplicate function: %v", err)
	}
	if _, err := functions.Open(64); err == nil {
		t.Fatal("out-of-range function")
	}
}
