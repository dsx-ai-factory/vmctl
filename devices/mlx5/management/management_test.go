// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package management_test

import (
	"encoding/binary"
	"github.com/nvidia-dev/vmctl/devices/mlx5/internal/testfs"
	"testing"
	"testing/synctest"
	"time"

	"github.com/nvidia-dev/vmctl/devices/mlx5/control"
	"github.com/nvidia-dev/vmctl/devices/mlx5/guest"
	"github.com/nvidia-dev/vmctl/devices/mlx5/management"
	"github.com/nvidia-dev/vmctl/pkg/device"
)

type bus struct {
	queues map[device.PeerID][]device.Message
	full   bool
}
type endpoint struct {
	bus *bus
	id  device.PeerID
}

func (e endpoint) List() []device.PeerInfo {
	return []device.PeerInfo{{ID: "host", Port: "host", Connected: true}, {ID: "dpu", Port: "dpu", Connected: true}, {ID: "server", Port: "server", Connected: true}}
}
func (e endpoint) TrySend(to device.PeerID, data []byte) device.SendResult {
	if e.bus.full && e.id == "server" {
		return device.SendFull
	}
	e.bus.queues[to] = append(e.bus.queues[to], device.Message{From: e.id, Data: append([]byte(nil), data...)})
	return device.SendQueued
}
func (e endpoint) TryReceive() (device.Message, bool) {
	q := e.bus.queues[e.id]
	if len(q) == 0 {
		return device.Message{}, false
	}
	e.bus.queues[e.id] = q[1:]
	return q[0], true
}

type registers struct{ server *management.Server }

func (r registers) Read(o uint64) (uint64, error) { return r.server.Read(o, 8), nil }
func (r registers) Write(o, v uint64) error       { r.server.Write(o, v, 8); return nil }

func transfer(t *testing.T, g *management.Gateway, space, address uint32, value *uint32) uint32 {
	t.Helper()
	ticket := g.Read(8, 4)
	g.Write(12, ticket, 4)
	if ticket == 0 || g.Read(12, 4) != ticket {
		t.Fatal("VSC lock failed")
	}
	g.Write(4, uint64(space), 4)
	if g.Read(4, 4)&(1<<29) == 0 {
		t.Fatalf("unsupported space %d", space)
	}
	if value != nil {
		g.Write(20, uint64(*value), 4)
		address |= 1 << 31
	}
	g.Write(16, uint64(address), 4)
	completed := g.Read(16, 4)
	if (completed&(1<<31) != 0) != (value == nil) {
		t.Fatal("VSC completion flag is wrong")
	}
	result := uint32(g.Read(20, 4))
	g.Write(12, 0, 4)
	return result
}
func write(t *testing.T, g *management.Gateway, space, address, value uint32) {
	t.Helper()
	transfer(t, g, space, address, &value)
}
func request(reg uint16, method byte, data []byte) []byte {
	b := make([]byte, 20+len(data))
	binary.BigEndian.PutUint16(b, 0x0804)
	binary.BigEndian.PutUint16(b[4:], reg)
	b[6], b[7] = method, 1
	binary.BigEndian.PutUint16(b[16:], 0x1800|uint16((len(data)+4)/4))
	copy(b[20:], data)
	return b
}
func submit(t *testing.T, g *management.Gateway, reg uint16, method byte, data []byte) {
	t.Helper()
	write(t, g, 10, 0, 123)
	if transfer(t, g, 10, 0, nil) != 123 {
		t.Fatal("ICMD semaphore failed")
	}
	b := request(reg, method, data)
	for i := 0; i < len(b); i += 4 {
		write(t, g, 1, 0x100000+uint32(i), binary.BigEndian.Uint32(b[i:]))
	}
	write(t, g, 1, 0, 0x90010001)
}
func receive(t *testing.T, g *management.Gateway, n int) ([]byte, byte) {
	t.Helper()
	if status := transfer(t, g, 1, 0, nil); status&0xffff != 0 {
		t.Fatalf("ICMD did not complete: %#x", status)
	}
	b := make([]byte, 20+n)
	for i := 0; i < len(b); i += 4 {
		binary.BigEndian.PutUint32(b[i:], transfer(t, g, 1, 0x100000+uint32(i), nil))
	}
	write(t, g, 10, 0, 0)
	if b[6]&0x80 == 0 {
		t.Fatal("missing response bit")
	}
	return b[20:], b[2]
}
func nv(kind uint32, data []byte) []byte {
	b := make([]byte, 12+len(data))
	binary.BigEndian.PutUint32(b, 0x03000200|uint32(len(data)))
	binary.BigEndian.PutUint32(b[4:], kind)
	copy(b[12:], data)
	return b
}

func TestOfficialRegisterPathSharesModeAndPersistsAtServer(t *testing.T) {
	network := &bus{queues: make(map[device.PeerID][]device.Message)}
	host, dpu := management.NewGateway(endpoint{network, "host"}), management.NewGateway(endpoint{network, "dpu"})
	server := management.NewServer(endpoint{network, "server"})
	path := testfs.New(t)
	if err := control.Initialize(t.Context(), path, control.ZeroTrust); err != nil {
		t.Fatal(err)
	}
	store, err := control.Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	backend, err := guest.NewManagementBackend(store, registers{server})
	if err != nil {
		t.Fatal(err)
	}
	exchange := func(g *management.Gateway, reg uint16, method byte, in []byte) ([]byte, byte) {
		t.Helper()
		submit(t, g, reg, method, in)
		if err := backend.Step(t.Context()); err != nil {
			t.Fatal(err)
		}
		return receive(t, g, len(in))
	}
	for _, g := range []*management.Gateway{host, dpu} {
		if id := transfer(t, g, 2, 0xf0014, nil); id != 0x214 {
			t.Fatalf("hardware identity: %#x", id)
		}
		out, status := exchange(g, 0x9034, 1, make([]byte, 16))
		if status != 0 || (binary.BigEndian.Uint32(out)&4 != 0) != (g == dpu) {
			t.Fatalf("caller privilege capability: %x status=%d", out, status)
		}
	}
	// mlxconfig reset sends MNVIA SET with an eight-byte, zeroed payload.
	if _, status := exchange(dpu, 0x9024, 2, nv(control.NVInternalCPU, make([]byte, 16))); status != 0 {
		t.Fatalf("write pending CPU mode: %d", status)
	}
	for _, tc := range []struct {
		gateway *management.Gateway
		method  byte
		data    []byte
		want    byte
	}{
		{host, 2, make([]byte, 8), control.NVWriteDenied},
		{dpu, 1, make([]byte, 8), 6},
		{dpu, 2, []byte{0, 0, 0, 1, 0, 0, 0, 0}, 7},
		{dpu, 2, make([]byte, 4), 7},
		{dpu, 2, make([]byte, 8), 0},
	} {
		if _, status := exchange(tc.gateway, 0x9033, tc.method, tc.data); status != tc.want {
			t.Fatalf("MNVIA method=%d payload=%x: status=%d want=%d", tc.method, tc.data, status, tc.want)
		}
	}
	if out, status := exchange(dpu, 0x9024, 1, nv(control.NVInternalCPU, make([]byte, 16))); status != 0 || binary.BigEndian.Uint32(out[12:]) != 1 {
		t.Fatalf("reset did not restore pending CPU default: %x status=%d", out, status)
	}
	// Exact MNVDA GET shape sent by official MFT 4.34.1: the caller
	// supplies capacity 256, not the TLV's 12-byte stored value length.
	getPCI := nv(control.NVGlobalPCI, make([]byte, 256))
	binary.BigEndian.PutUint32(getPCI, 0x02090100)
	pci, status := exchange(host, 0x9024, 1, getPCI)
	if status != 0 || binary.BigEndian.Uint32(pci)&0x1ff != 12 || binary.BigEndian.Uint32(pci[16:]) != 0x80000002 {
		t.Fatalf("full-size MFT read buffer: %x, %d", pci, status)
	}
	// Captured mstconfig -e query headers: NEXT=0, CURRENT=1,
	// FACTORY=2. MFT reads CURRENT internal CPU state after set_raw.
	for _, tc := range []struct {
		name   string
		header uint32
		method byte
		status byte
	}{
		{"factory", 0x02890100, 1, 0},
		{"current CPU configuration", 0x02490100, 1, 0},
		{"reserved", 0x02c90100, 1, 7},
		{"factory write denied", 0x02890100, 2, 7},
		{"current write denied", 0x02490100, 2, 7},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := nv(control.NVInternalCPU, make([]byte, 256))
			binary.BigEndian.PutUint32(in, tc.header)
			out, status := exchange(dpu, 0x9024, tc.method, in)
			if status != tc.status {
				t.Fatalf("status=%d, want %d", status, tc.status)
			}
			if status == 0 && (binary.BigEndian.Uint32(out)&0x1ff != 16 || binary.BigEndian.Uint32(out[12:]) != 1) {
				t.Fatalf("internal CPU TLV: %x", out)
			}
		})
	}
	priv := nv(control.NVHostPrivilege, make([]byte, 4))
	if _, status := exchange(host, 0x9024, 2, priv); status != control.NVWriteDenied {
		t.Fatalf("host escalated: %d", status)
	}
	if _, status := exchange(dpu, 0x9024, 2, priv); status != 0 {
		t.Fatalf("DPU grant failed: %d", status)
	}
	out, status := exchange(host, 0x9024, 1, priv)
	if status != 0 || binary.BigEndian.Uint32(out[12:]) != 0 {
		t.Fatalf("host query after grant: %x, %d", out, status)
	}
	state, err := store.Query(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if state.Mode != control.TrustedHost || state.Generation != 4 {
		t.Fatalf("split mode authority: %+v", state)
	}
	// Official mlxconfig SET includes sriov_valid, independently of the
	// SRIOV enable bit in the second word.
	setPCI := nv(control.NVGlobalPCI, []byte{0x80, 0, 0, 0, 0x80, 0, 0, 1, 0, 0, 0, 0})
	binary.BigEndian.PutUint32(setPCI, 0x0209000c)
	if _, status := exchange(host, 0x9024, 2, setPCI); status != 0 {
		t.Fatalf("MFT sriov_valid write: %d", status)
	}
	binary.BigEndian.PutUint32(priv[12:], 0x10000000)
	network.full = true
	submit(t, dpu, 0x9024, 2, priv)
	for range 3 {
		if err := backend.Step(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	state, err = store.Query(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if state.Generation != 6 {
		t.Fatalf("backpressure reapplied write: %+v", state)
	}
	network.full = false
	if err := backend.Step(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, status := receive(t, dpu, len(priv)); status != 0 {
		t.Fatalf("restrict failed: %d", status)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = control.Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	backend, err = guest.NewManagementBackend(store, registers{server})
	if err != nil {
		t.Fatal(err)
	}
	out, status = exchange(host, 0x9024, 1, priv)
	if status != 0 || binary.BigEndian.Uint32(out[12:]) != 0x10000000 {
		t.Fatalf("server restart lost privilege: %x, %d", out, status)
	}
	if _, status := exchange(host, 0x9024, 2, nv(control.NVGlobalPCI, make([]byte, 12))); status != control.NVWriteDenied {
		t.Fatalf("restricted host changed NVConfig: %d", status)
	}
	// A saved next-boot change must not masquerade as the active CPU profile.
	if _, status := exchange(dpu, 0x9024, 2, nv(control.NVInternalCPU, make([]byte, 16))); status != 0 {
		t.Fatalf("save CPU configuration: %d", status)
	}
	currentCPU := nv(control.NVInternalCPU, make([]byte, 256))
	binary.BigEndian.PutUint32(currentCPU, 0x02490100)
	current, status := exchange(dpu, 0x9024, 1, currentCPU)
	if status != 0 || binary.BigEndian.Uint32(current[12:]) != 1 {
		t.Fatalf("current CPU configuration followed pending NV write: %x, %d", current, status)
	}
	next, status := exchange(dpu, 0x9024, 1, nv(control.NVInternalCPU, make([]byte, 256)))
	if status != 0 || binary.BigEndian.Uint32(next[12:]) != 0 {
		t.Fatalf("pending CPU configuration lost: %x, %d", next, status)
	}
	unsupported := nv(control.NVGlobalPCI, make([]byte, 256))
	binary.BigEndian.PutUint32(unsupported, 0x02490100)
	if _, status := exchange(dpu, 0x9024, 1, unsupported); status != 7 {
		t.Fatalf("unmodeled current configuration accepted: %d", status)
	}

}

func TestGatewayRejectsMalformedCommandsAndSpoofedOrLateResponses(t *testing.T) {
	network := &bus{queues: make(map[device.PeerID][]device.Message)}
	g := management.NewGateway(endpoint{network, "host"})
	write(t, g, 10, 0, 123)
	write(t, g, 1, 0, 0x90010001)
	if result := transfer(t, g, 1, 0, nil); result&0xffff != 3<<8 {
		t.Fatalf("malformed mailbox: %#x", result)
	}
	write(t, g, 10, 0, 0)
	submit(t, g, 0x9034, 1, make([]byte, 16))
	old := network.queues["server"][0].Data
	f, valid := management.Decode(old)
	if !valid {
		t.Fatal("invalid request frame")
	}
	f.SetReply()
	network.queues["host"] = []device.Message{{From: "dpu", Data: f[:]}}
	if transfer(t, g, 1, 0, nil)&1 == 0 {
		t.Fatal("accepted forged server response")
	}
	g.Reset()
	submit(t, g, 0x9034, 1, make([]byte, 16))
	network.queues["host"] = []device.Message{{From: "server", Data: f[:]}}
	if transfer(t, g, 1, 0, nil)&1 == 0 {
		t.Fatal("accepted response from before reset")
	}
	for _, b := range [][]byte{nil, request(0x9034, 1, nil), request(0x9034, 3, make([]byte, 16)), request(0x9034, 1, make([]byte, 516))} {
		if _, _, _, valid := management.RegisterRequest(b); valid {
			t.Fatalf("accepted malformed request: %x", b[:min(len(b), 20)])
		}
	}
}

func TestGatewayTimesOutWithoutServerResponse(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		network := &bus{queues: make(map[device.PeerID][]device.Message)}
		gateway := management.NewGateway(endpoint{network, "host"})
		submit(t, gateway, 0x9034, 1, make([]byte, 16))
		if transfer(t, gateway, 1, 0, nil)&1 == 0 {
			t.Fatal("command completed without a server response")
		}
		time.Sleep(3 * time.Second)
		if status := transfer(t, gateway, 1, 0, nil); status&0xffff != 6<<8 {
			t.Fatalf("missing backend did not time out: %#x", status)
		}
	})
}
