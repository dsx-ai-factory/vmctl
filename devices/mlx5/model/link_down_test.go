// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"testing"

	"github.com/nvidia-dev/vmctl/devices/mlx5/internal/statistics"
	"github.com/nvidia-dev/vmctl/devices/mlx5/packet"
	"github.com/nvidia-dev/vmctl/pkg/device"
)

type discardableTestLink struct{ testLink }

func (l *discardableTestLink) Discard() { l.rx = nil }

func TestHostGateFlapDiscardsPFAndVFPackets(t *testing.T) {
	host, dpu, hp, dp := hostFunctionPair(t)
	host.enabled, host.initialized = true, true
	dpu.enabled, dpu.initialized = true, true
	host.vfEnabled[0] = true
	vf, err := host.NewVF(0, host.memory)
	if err != nil {
		t.Fatal(err)
	}
	defer vf.Close()
	exchangeHostFunctions(t, host, dpu, 3)
	pfLink := &discardableTestLink{testLink{rx: [][]byte{ethernetFrame()}}}
	vfLink := &discardableTestLink{testLink{rx: [][]byte{ethernetFrame()}}}
	host.SetPacketLink(pfLink)
	vf.SetPacketLink(vfLink)
	for _, state := range []byte{0, 1} {
		frame := hostFrame(4)
		frame[9] = state
		if dp.TrySend(hp.id, frame) != device.SendQueued {
			t.Fatal("gate policy send failed")
		}
	}
	if err := host.handleHostFunctions(); err != nil {
		t.Fatal(err)
	}
	if len(pfLink.rx) != 0 || len(vfLink.rx) != 0 {
		t.Fatal("host gate flap retained packets")
	}
}

func TestPFLinkFlapDiscardsBeforeVFCallback(t *testing.T) {
	host, _, _, _ := hostFunctionPair(t)
	host.enabled, host.initialized = true, true
	host.vfEnabled[0] = true
	vf, err := host.NewVF(0, host.memory)
	if err != nil {
		t.Fatal(err)
	}
	defer vf.Close()
	link := &discardableTestLink{testLink{rx: [][]byte{ethernetFrame()}}}
	vf.SetPacketLink(link)
	id := createTestEQ(t, vf)
	vf.eqs[id].mask[0] = 1 << 9
	for _, state := range []byte{0, 2} {
		in := make([]byte, 16)
		in[8], in[11], in[15] = 0x80, 1, state<<4
		if out := firmware(t, host, 0x751, in, 16); out[0] != 0 {
			t.Fatalf("VF policy: %x", out)
		}
	}
	if len(link.rx) != 0 {
		t.Fatal("coalesced link flap preserved stale packets")
	}
	if vf.eqs[id].producer != 0 {
		t.Fatal("PF callback performed VF event DMA")
	}
	if !vf.linkUp() {
		t.Fatal("link flap did not restore link")
	}
}

func TestLinkDownDiscardsFunctionPackets(t *testing.T) {
	for _, queuedBeforeDown := range []bool{true, false} {
		name := "incoming-while-down"
		if queuedBeforeDown {
			name = "queued-before-down"
		}
		t.Run(name, func(t *testing.T) {
			m, _, _ := packetFixture(t)
			host := &hostFunctionPeers{id: "host", role: "server", connected: true, capacity: 128}
			remote := &hostFunctionPeers{id: "remote", role: "server", connected: true, capacity: 128}
			host.remote, remote.remote = remote, host
			var stats statistics.Collection
			functions := packet.NewFunctions(host)
			functions.SetStatistics(&stats)
			vf, err := functions.Open(1)
			if err != nil {
				t.Fatal(err)
			}
			defer vf.Close()
			pf, err := functions.Open(0)
			if err != nil {
				t.Fatal(err)
			}
			defer pf.Close()
			m.SetPacketLink(vf)
			sender := packet.NewClient(remote, 1)
			defer sender.Close()
			send := func() {
				t.Helper()
				if !sender.TryTransmit(ethernetFrame()) {
					t.Fatal("send failed")
				}
				// The PF demultiplexes traffic even if the VF never runs again.
				if _, ok := pf.TryReceive(); ok {
					t.Fatal("VF frame delivered to PF")
				}
			}
			if queuedBeforeDown {
				send()
				if stats.Snapshot()["transport/1"]["queue_depth"] != 1 {
					t.Fatal("expected a queued VF frame")
				}
			}
			in, out := make([]byte, 16), make([]byte, 16)
			if err := m.portCommand(0x751, in, out); err != nil {
				t.Fatal(err)
			}
			if !queuedBeforeDown {
				for range 100 {
					send()
				}
			}
			if depth := stats.Snapshot()["transport/1"]["queue_depth"]; depth != 0 {
				t.Fatalf("down VF retains %d packets", depth)
			}
			if !queuedBeforeDown && stats.Snapshot()["transport/1"]["rx_link_down_drops"] != 100 {
				t.Fatal("incoming link-down drops not counted")
			}
			pfSender := packet.NewClient(remote, 0)
			defer pfSender.Close()
			if !pfSender.TryTransmit(ethernetFrame()) {
				t.Fatal("PF send failed")
			}
			if frame, ok := pf.TryReceive(); !ok || !bytes.Equal(frame, ethernetFrame()) {
				t.Fatal("down VF blocked PF traffic")
			}
			in[15] = 2 << 4
			if err := m.portCommand(0x751, in, out); err != nil {
				t.Fatal(err)
			}
			if _, ok := vf.TryReceive(); ok {
				t.Fatal("stale frame survived link down/up")
			}
			send()
			if frame, ok := vf.TryReceive(); !ok || !bytes.Equal(frame, ethernetFrame()) {
				t.Fatal("link up did not restore receive")
			}
		})
	}
}

func TestDownLinkDrainsPacketsWithoutDMA(t *testing.T) {
	m, mem, link := packetFixture(t)
	m.port.vportAdmin = 0
	trace := &tracedMemory{Memory: mem}
	m.memory = trace
	for range 100 {
		link.rx = append(link.rx, ethernetFrame())
	}
	for range 3 {
		if err := m.HandleEvents(); err != nil {
			t.Fatal(err)
		}
	}
	if len(link.rx) != 0 || len(trace.reads) != 0 || m.cqs[2].producer != 0 {
		t.Fatalf("down link: pending=%d DMA reads=%v completions=%d", len(link.rx), trace.reads, m.cqs[2].producer)
	}
}
