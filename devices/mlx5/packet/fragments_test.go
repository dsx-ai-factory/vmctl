// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package packet

import (
	"bytes"
	"encoding/binary"
	"testing"

	"github.com/nvidia-dev/vmctl/pkg/device"
)

type limitedPeers struct {
	peers
	budget int
}

func (p *limitedPeers) TrySend(to device.PeerID, data []byte) device.SendResult {
	if p.budget == 0 {
		return device.SendFull
	}
	p.budget--
	return p.peers.TrySend(to, data)
}

func jumboFragments(t *testing.T) ([]byte, []device.Message) {
	t.Helper()
	raw := &limitedPeers{peers: peers{result: device.SendQueued}, budget: 1}
	sender := framePeers(raw)
	wire := encode(3, bytes.Repeat([]byte{0x79}, 9238))
	if result := sender.TrySend("server", wire); result != device.SendFull || len(raw.tx) != 1 {
		t.Fatalf("partial send: %v %d", result, len(raw.tx))
	}
	raw.budget = 3
	if result := sender.TrySend("server", wire); result != device.SendQueued || len(raw.tx) != 3 {
		t.Fatalf("resumed send duplicated fragments: %v %d", result, len(raw.tx))
	}
	for index := range raw.tx {
		if len(raw.tx[index].Data) > device.MaxMessageSize {
			t.Fatal("core peer limit exceeded")
		}
		raw.tx[index].From = "host"
	}
	return wire, raw.tx
}

func TestJumboFragmentsPreserveOriginAndBackpressure(t *testing.T) {
	wire, fragments := jumboFragments(t)
	raw := &peers{members: []device.PeerInfo{{ID: "host", Port: "host"}}, rx: fragments}
	receiver := framePeers(NewRouter(raw).Packets())
	got, ok := receiver.TryReceive()
	if !ok || got.From != "host" || !bytes.Equal(got.Data, wire) {
		t.Fatal("jumbo frame changed")
	}
	if _, ok := receiver.TryReceive(); ok {
		t.Fatal("duplicate frame")
	}
}

func TestJumboFragmentsRejectMalformedAndForeignSequences(t *testing.T) {
	for _, kind := range []string{"missing", "foreign", "sequence", "oversize", "duplicate"} {
		t.Run(kind, func(t *testing.T) {
			_, fragments := jumboFragments(t)
			switch kind {
			case "missing":
				fragments = fragments[1:]
			case "foreign":
				fragments[1].From = "unknown"
			case "sequence":
				fragments[1].Data[12]++
			case "oversize":
				binary.LittleEndian.PutUint16(fragments[1].Data[8:], 65535)
			case "duplicate":
				fragments = append(fragments[:2], fragments[1], fragments[2])
			}
			raw := &peers{members: []device.PeerInfo{{ID: "host", Port: "host"}}, rx: fragments}
			receiver := framePeers(raw)
			if _, ok := receiver.TryReceive(); ok {
				t.Fatal("invalid fragments assembled")
			}
			wire, good := jumboFragments(t)
			raw.rx = good
			if got, ok := receiver.TryReceive(); !ok || !bytes.Equal(got.Data, wire) {
				t.Fatal("valid frame could not recover")
			}
		})
	}
}

func TestClosingVFDiscardsPartialJumboSend(t *testing.T) {
	raw := &limitedPeers{peers: peers{members: []device.PeerInfo{{ID: "s", Port: "server"}}, result: device.SendQueued}, budget: 1}
	functions := NewFunctions(raw)
	vf, err := functions.Open(3)
	if err != nil {
		t.Fatal(err)
	}
	if vf.TryTransmit(bytes.Repeat([]byte{1}, 9238)) {
		t.Fatal("partial send completed")
	}
	vf.Close()
	pf, err := functions.Open(0)
	if err != nil {
		t.Fatal(err)
	}
	raw.budget = 1
	if !pf.TryTransmit(bytes.Repeat([]byte{2}, 60)) {
		t.Fatal("closed VF blocked sibling")
	}
}
