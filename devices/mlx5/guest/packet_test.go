// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package guest

import (
	"bytes"
	"errors"
	"fmt"
	"github.com/nvidia-dev/vmctl/devices/mlx5/packet"
	"github.com/nvidia-dev/vmctl/pkg/device"
	"testing"
)

type packetRegisters struct {
	bar       *packet.BAR
	result    *uint64
	counts    *uint64
	secondary *uint64
}

func (r packetRegisters) Read(offset uint64) (uint64, error) {
	if offset == packet.SecondaryFunctions && r.secondary != nil {
		return *r.secondary, nil
	}
	if offset == packet.FunctionCounts && r.counts != nil {
		return *r.counts, nil
	}
	if offset == packet.TXResult && r.result != nil {
		return *r.result, nil
	}
	return r.bar.Read(offset, 8), nil
}
func (r packetRegisters) Write(offset, value uint64) error { r.bar.Write(offset, value, 8); return nil }

type framePort struct {
	rx, tx       [][]byte
	full, closed bool
}

func (p *framePort) ReadFrame() ([]byte, bool, error) {
	if len(p.rx) == 0 {
		return nil, false, nil
	}
	frame := p.rx[0]
	p.rx = p.rx[1:]
	return frame, true, nil
}
func (p *framePort) WriteFrame(frame []byte) (bool, error) {
	if p.full {
		return false, nil
	}
	p.tx = append(p.tx, bytes.Clone(frame))
	return true, nil
}
func (p *framePort) Close() error { p.closed = true; return nil }

func packetRig(t *testing.T) (*PacketBackend, *packet.Client, *endpoint, map[uint16]*framePort) {
	return packetRigMode(t, false)
}
func packetRigMode(t *testing.T, dma bool) (*PacketBackend, *packet.Client, *endpoint, map[uint16]*framePort) {
	t.Helper()
	network := map[device.PeerID]*endpoint{}
	for _, port := range []string{"host", "dpu", "server"} {
		id := device.PeerID(port)
		network[id] = &endpoint{id: id, port: port, network: network}
	}
	var registers Registers = packetRegisters{bar: packet.NewBAR(network["server"])}
	if dma {
		memory := &bulkTestMemory{}
		b := packet.NewDMABAR(network["server"], memory)
		b.Write(packet.TXAddress, 0x1000, 8)
		b.Write(packet.RXAddress, 0x2000, 8)
		registers = &bulkTestRegisters{packetRegisters: packetRegisters{bar: b}, memory: memory}
	}
	ports := map[uint16]*framePort{}
	backend, err := NewPacketBackend(registers, func(role, function uint16) (PacketPort, error) {
		p := &framePort{}
		if function == 0 {
			ports[role] = p
		}
		return p, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := backend.Close(); err != nil {
			t.Error(err)
		}
	})
	return backend, packet.NewClient(network["host"], 0), network["server"], ports
}

func TestPacketBackendBidirectionalTransferAndBackpressure(t *testing.T) {
	for _, dma := range []bool{false, true} {
		for _, size := range []int{60, 1572, 9238} {
			t.Run(fmt.Sprintf("dma=%v/size=%d", dma, size), func(t *testing.T) {
				backend, host, server, ports := packetRigMode(t, dma)
				frame := bytes.Repeat([]byte{0x42}, size)
				if !host.TryTransmit(frame) {
					t.Fatal("send")
				}
				ports[1].full = true
				if err := backend.Step(); err != nil {
					t.Fatal(err)
				}
				if len(ports[1].tx) != 0 {
					t.Fatal("ignored TAP backpressure")
				}
				ports[1].full = false
				if err := backend.Step(); err != nil {
					t.Fatal(err)
				}
				if len(ports[1].tx) != 1 || !bytes.Equal(ports[1].tx[0], frame) || len(ports[2].tx) != 0 {
					t.Fatal("wrong TAP packet or origin")
				}
				ports[1].rx = append(ports[1].rx, frame)
				server.full = true
				if err := backend.Step(); err != nil {
					t.Fatal(err)
				}
				if _, ok := host.TryReceive(); ok || backend.pending == nil {
					t.Fatal("ignored device backpressure")
				}
				server.full = false
				if err := backend.Step(); err != nil {
					t.Fatal(err)
				}
				received, ok := host.TryReceive()
				if !ok || !bytes.Equal(received, frame) {
					t.Fatal("host RX frame")
				}
				if backend.pending != nil {
					t.Fatal("pending frame retained after acceptance")
				}
			})
		}
	}
}

func TestPacketBackendRejectsTruncatedResult(t *testing.T) {
	backend, _, _, ports := packetRig(t)
	result := uint64(257)
	registers := backend.registers.(packetRegisters)
	registers.result = &result
	backend.registers = registers
	ports[1].rx = append(ports[1].rx, make([]byte, 60))
	err := backend.Step()
	if err == nil || err.Error() != "Device packet could not be queued\n  system error: transport result 257" {
		t.Fatalf("unexpected result: %v", err)
	}
}

func TestPacketBackendClosesEarlierTAPOnCreateFailure(t *testing.T) {
	cause := errors.New("TAP unavailable")
	first := &framePort{}
	registers := packetRegisters{bar: packet.NewBAR(&endpoint{network: map[device.PeerID]*endpoint{}})}
	_, err := NewPacketBackend(registers, func(role, function uint16) (PacketPort, error) {
		if role == 1 && function == 0 {
			return first, nil
		}
		return nil, cause
	})
	if !errors.Is(err, cause) || !first.closed {
		t.Fatalf("cleanup: closed=%t err=%v", first.closed, err)
	}
}

func TestPacketBackendRoutesVFThroughItsOwnTAP(t *testing.T) {
	for _, function := range []uint16{1, 16, 32} {
		t.Run(fmt.Sprintf("VF%d", function-1), func(t *testing.T) {
			backend, _, server, pfPorts := packetRig(t)
			vf := packet.NewClient(server.network["host"], function)
			frame := bytes.Repeat([]byte{0x71}, 60)
			if !vf.TryTransmit(frame) {
				t.Fatal("VF send")
			}
			if err := backend.Step(); err != nil {
				t.Fatal(err)
			}
			port := backend.ports[1<<16|uint64(function)].(*framePort)
			if len(port.tx) != 1 || !bytes.Equal(port.tx[0], frame) || len(pfPorts[1].tx) != 0 || len(pfPorts[2].tx) != 0 {
				t.Fatal("VF packet reached another function")
			}
			port.rx = append(port.rx, frame)
			if err := backend.Step(); err != nil {
				t.Fatal(err)
			}
			if received, ok := vf.TryReceive(); !ok || !bytes.Equal(received, frame) {
				t.Fatal("VF reply identity changed")
			}
		})
	}
}

func TestPacketBackendReconcilesThirtyTwoVFsAndDropsRemovedTraffic(t *testing.T) {
	backend, _, _, _ := packetRig(t)
	if err := backend.SetHostFunctions(33); err != nil {
		t.Fatal(err)
	}
	lastID := uint64(1<<16 | 32)
	last := backend.ports[lastID].(*framePort)
	first := backend.ports[1<<16|1]
	backend.destination = lastID
	backend.pending = make([]byte, 60)
	if err := backend.SetHostFunctions(3); err != nil {
		t.Fatal(err)
	}
	if !last.closed || backend.ports[lastID] != nil || backend.pending != nil || len(backend.ports) != 5 {
		t.Fatal("removed VF retained its TAP or queued traffic")
	}
	if backend.ports[1<<16|1] != first {
		t.Fatal("retained VF TAP was replaced")
	}
	if err := backend.SetHostFunctions(33); err != nil {
		t.Fatal(err)
	}
	if backend.ports[lastID] == nil || backend.ports[lastID] == last || len(backend.ports) != 35 {
		t.Fatal("new capacity did not create fresh VF TAPs")
	}
	for _, count := range []uint16{0, 34} {
		if err := backend.SetHostFunctions(count); err == nil || err.Error() != "Device host function count is invalid" {
			t.Fatalf("count %d: %v", count, err)
		}
	}
}

func TestPacketBackendRejectsInvalidFunctionCounts(t *testing.T) {
	for _, counts := range []uint64{0, 1, 1 << 16, 65 | 1<<16, 1 | 65<<16, 1<<32 | 1<<16 | 1} {
		registers := packetRegisters{bar: packet.NewBAR(&endpoint{network: map[device.PeerID]*endpoint{}}), counts: &counts}
		_, err := NewPacketBackend(registers, func(uint16, uint16) (PacketPort, error) { t.Fatal("opened TAP for malformed counts"); return nil, nil })
		if err == nil || err.Error() != "Device packet function counts are invalid" {
			t.Fatalf("counts %x: %v", counts, err)
		}
	}
}

func TestPhysicalUplinksKeepIndependentOriginsAndDestinations(t *testing.T) {
	backend, _, server, ports := packetRig(t)
	server.network["dpu-b"] = &endpoint{id: "dpu-b", port: "dpu-b", network: server.network}
	clients := []*packet.Client{packet.NewClient(server.network["dpu"], 0), packet.NewClient(server.network["dpu-b"], 0)}
	// Identical Ethernet bytes must not merge two physical origins.
	frame := bytes.Repeat([]byte{0x42}, 9238)
	for i, client := range clients {
		if !client.TryTransmit(frame) {
			t.Fatal("transmit")
		}
		if err := backend.Step(); err != nil {
			t.Fatal(err)
		}
		role := uint16(i + 2)
		if ports[role] == nil || len(ports[role].tx) != 1 || !bytes.Equal(ports[role].tx[0], frame) {
			t.Fatalf("wrong uplink TAP for role %d", role)
		}
	}
	if err := backend.SetHostFunctions(1); err != nil {
		t.Fatal(err)
	}
	for i := range clients {
		role := uint16(i + 2)
		ports[role].rx = append(ports[role].rx, frame)
		if err := backend.Step(); err != nil {
			t.Fatal(err)
		}
		got, ok := clients[i].TryReceive()
		if !ok || !bytes.Equal(got, frame) {
			t.Fatalf("missing reply for uplink %d", i)
		}
		if _, leaked := clients[1-i].TryReceive(); leaked {
			t.Fatal("reply crossed physical uplinks")
		}
	}
}

func TestSecondaryPacketCountCompatibility(t *testing.T) {
	for _, count := range []uint64{0, 65} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			registers := packetRegisters{bar: packet.NewBAR(&endpoint{network: map[device.PeerID]*endpoint{}}), secondary: &count}
			b, err := NewPacketBackend(registers, func(role, function uint16) (PacketPort, error) {
				if role == 3 {
					t.Fatal("opened secondary TAP for unsupported count")
				}
				return &framePort{}, nil
			})
			if count == 65 {
				if err == nil {
					t.Fatal("accepted invalid count")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := b.Close(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
