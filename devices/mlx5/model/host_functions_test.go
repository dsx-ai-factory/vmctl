// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"encoding/binary"
	"math/bits"
	"testing"

	"github.com/nvidia-dev/vmctl/devices/mlx5/internal/statistics"
	"github.com/nvidia-dev/vmctl/pkg/device"
)

type hostFunctionPeers struct {
	id        device.PeerID
	role      string
	remote    *hostFunctionPeers
	rx        []device.Message
	connected bool
	capacity  int
}

func (p *hostFunctionPeers) List() []device.PeerInfo {
	return []device.PeerInfo{{ID: p.remote.id, Port: p.remote.role, Connected: p.connected}}
}
func (p *hostFunctionPeers) TrySend(to device.PeerID, b []byte) device.SendResult {
	if !p.connected {
		return device.SendDisconnected
	}
	if to != p.remote.id {
		return device.SendUnauthorized
	}
	if len(p.remote.rx) >= p.capacity {
		return device.SendFull
	}
	p.remote.rx = append(p.remote.rx, device.Message{From: p.id, Data: bytes.Clone(b)})
	return device.SendQueued
}
func (p *hostFunctionPeers) TryReceive() (device.Message, bool) {
	if len(p.rx) == 0 {
		return device.Message{}, false
	}
	msg := p.rx[0]
	p.rx = p.rx[1:]
	return msg, true
}
func hostFunctionPair(t *testing.T) (*Model, *Model, *hostFunctionPeers, *hostFunctionPeers) {
	t.Helper()
	host, _ := newTestModel(t)
	dpu, _ := newTestModel(t)
	hp := &hostFunctionPeers{id: "h", role: "host", connected: true, capacity: 128}
	dp := &hostFunctionPeers{id: "d", role: "dpu", connected: true, capacity: 128}
	hp.remote, dp.remote = dp, hp
	if err := host.DeclareVFs(MaxVFs); err != nil {
		t.Fatal(err)
	}
	if err := dpu.DeclareSFs(); err != nil {
		t.Fatal(err)
	}
	dpu.SetSwitchManager(0x0200000012345678)
	for _, c := range []struct {
		m        *Model
		p        device.Peers
		embedded bool
	}{{host, hp, false}, {dpu, dp, true}} {
		c.m.ConfigureHostFunctions(c.p, c.embedded, true, MaxVFs, [6]byte{2, 1, 2, 3, 4, 0})
	}
	return host, dpu, hp, dp
}
func exchangeHostFunctions(t *testing.T, host, dpu *Model, rounds int) {
	t.Helper()
	for range rounds {
		for _, m := range []*Model{host, dpu} {
			if err := m.HandleEvents(); err != nil {
				t.Fatal(err)
			}
		}
	}
}
func hostVFCount(t *testing.T, m *Model) uint16 {
	t.Helper()
	out := firmware(t, m, 0x740, make([]byte, 16), 128)
	if out[0] != 0 || binary.BigEndian.Uint16(out[20:]) != MaxVFs {
		t.Fatalf("query functions: %x", out)
	}
	return binary.BigEndian.Uint16(out[18:])
}
func TestEmbeddedHostFunctionDiscovery(t *testing.T) {
	host, dpu, _, _ := hostFunctionPair(t)
	if got := bits.ReverseBytes32(uint32(dpu.Read(0x1fc, 4))); got != 1<<23 {
		t.Fatalf("ECPU bit: %x", got)
	}
	enable := make([]byte, 16)
	enable[8] = 0x80
	if out := firmware(t, dpu, 0x104, enable, 12); out[0] != 0 {
		t.Fatalf("enable ECPF: %x", out)
	}
	query := make([]byte, 16)
	general := firmware(t, dpu, 0x100, query, 4112)
	if id := get(general[16:], "cmd_hca_cap", "vhca_id"); id <= MaxVFs+1 || id >= 0x8000 {
		t.Fatalf("manager ID aliases the host or creates negative devlink indexes: %d", id)
	}
	query[7] = 19
	caps := firmware(t, dpu, 0x100, query, 4112)
	if caps[0] != 0 || caps[19] != 0x40 {
		t.Fatalf("missing e-switch event/ECPF capabilities: %x", caps[:32])
	}
	query[7] = 0
	query[8] = 0x80
	caps = firmware(t, dpu, 0x100, query, 4112)
	if caps[0] != 0 || get(caps[16:], "cmd_hca_cap", "sf") != 0 || get(caps[16:], "cmd_hca_cap", "eswitch_manager") != 0 {
		t.Fatal("host PF inherited DPU SF/manager capabilities")
	}
	if out := firmware(t, host, 0x740, make([]byte, 16), 128); out[0] != 2 {
		t.Fatal("host acquired embedded-manager command")
	}
	if out := firmware(t, dpu, 0x740, make([]byte, 16), 64); out[0] != 0x51 {
		t.Fatal("short reply accepted")
	}
	dpu.initialized = true
	remote := make([]byte, 16)
	remote[8] = 0x80
	remote[11] = 6
	context := firmware(t, dpu, 0x754, remote, 272)
	if context[0] != 0 || !bytes.Equal(context[262:268], []byte{2, 1, 2, 3, 4, 6}) {
		t.Fatalf("VF5 remote address: %x", context)
	}
	remote[11] = MaxVFs + 1
	if out := firmware(t, dpu, 0x754, remote, 272); out[0] != 3 {
		t.Fatal("out-of-range remote vport accepted")
	}
}
func TestHostVFLifecyclePublishesWholeSetAndNativeEvents(t *testing.T) {
	host, dpu, _, _ := hostFunctionPair(t)
	host.enabled, host.initialized = true, true
	id := createTestEQ(t, dpu)
	eq := dpu.eqs[id]
	eq.mask[0] = 1 << 14
	// Enabling firmware functions alone must not announce partially created PCI VFs.
	for i := range 6 {
		host.vfEnabled[i] = true
	}
	exchangeHostFunctions(t, host, dpu, 3)
	if n := hostVFCount(t, dpu); n != 0 {
		t.Fatalf("premature VF count %d", n)
	}
	vf, err := host.NewVF(0, host.memory)
	if err != nil {
		t.Fatal(err)
	}
	exchangeHostFunctions(t, host, dpu, 2)
	if n := hostVFCount(t, dpu); n != 6 || eq.producer != 1 {
		t.Fatalf("count/event=%d/%d", n, eq.producer)
	}
	vf.Reset()
	exchangeHostFunctions(t, host, dpu, 2)
	if n := hostVFCount(t, dpu); n != 6 {
		t.Fatal("VF reset removed the PCI function")
	}
	vf.Close()
	exchangeHostFunctions(t, host, dpu, 2)
	if n := hostVFCount(t, dpu); n != 0 || eq.producer != 2 {
		t.Fatalf("removal count/event=%d/%d", n, eq.producer)
	}
}
func TestHostTopologyBackpressureAuthenticationAndReconnect(t *testing.T) {
	host, dpu, hp, dp := hostFunctionPair(t)
	hp.capacity, dp.capacity = 1, 1
	host.enabled, host.initialized = true, true
	host.vfEnabled[0] = true
	vf, err := host.NewVF(0, host.memory)
	if err != nil {
		t.Fatal(err)
	}
	defer vf.Close()
	vf.SetMAC([6]byte{2, 9, 8, 7, 6, 5})
	exchangeHostFunctions(t, host, dpu, 50)
	if n := hostVFCount(t, dpu); n != 1 {
		t.Fatalf("bounded queue lost topology: %d", n)
	}
	if dpu.hostFunctions.ports[1].port.mac != vf.port.mac {
		t.Fatal("snapshot starved after transport backpressure")
	}
	bad := hostFrame(1)
	bad[9] = 16
	dp.rx = append(dp.rx, device.Message{From: "server", Data: bad})
	exchangeHostFunctions(t, host, dpu, 2)
	if n := hostVFCount(t, dpu); n != 1 {
		t.Fatal("unauthorized peer changed topology")
	}
	hp.connected, dp.connected = false, false
	exchangeHostFunctions(t, host, dpu, 2)
	if n := hostVFCount(t, dpu); n != 0 {
		t.Fatal("disconnected host retained live VFs")
	}
	hp.connected, dp.connected = true, true
	exchangeHostFunctions(t, host, dpu, 50)
	if n := hostVFCount(t, dpu); n != 1 {
		t.Fatal("reconnect did not republish snapshot")
	}
}
func TestHostVFCountChangeRetainsZeroBarrier(t *testing.T) {
	_, dpu, _, _ := hostFunctionPair(t)
	if err := dpu.setHostFunctionCount(6); err != nil {
		t.Fatal(err)
	}
	if n := hostVFCount(t, dpu); n != 6 {
		t.Fatalf("initial observed count: %d", n)
	}
	for _, n := range []uint16{6, 0, 4, 4} {
		if err := dpu.setHostFunctionCount(n); err != nil {
			t.Fatal(err)
		}
	}
	if n := hostVFCount(t, dpu); n != 0 {
		t.Fatalf("Linux never observed teardown: %d", n)
	}
	if n := hostVFCount(t, dpu); n != 4 {
		t.Fatalf("replacement count: %d", n)
	}
}

func TestInitialHostFunctionQueryUsesLatestTopology(t *testing.T) {
	_, dpu, _, _ := hostFunctionPair(t)
	// Host firmware probes and resets can run before the DPU enters
	// switchdev. Its first discovery must return the currently attached set,
	// rather than a teardown barrier for VFs it never observed.
	for _, n := range []uint16{2, 0, 1, 0, 2, 0, 16, 0, 16} {
		if err := dpu.setHostFunctionCount(n); err != nil {
			t.Fatal(err)
		}
	}
	if n := hostVFCount(t, dpu); n != 16 {
		t.Fatalf("initial discovery returned stale topology: %d", n)
	}
}

func TestEmbeddedCapacitySurvivesHostOnlyConfigurationRestart(t *testing.T) {
	host, dpu, hp, dp := hostFunctionPair(t)
	host.ConfigureHostFunctions(hp, false, true, 2, [6]byte{2, 1, 2, 3, 4, 0})
	dpu.ConfigureHostFunctions(dp, true, true, 2, [6]byte{2, 1, 2, 3, 4, 0})
	dpu.enabled, dpu.initialized = true, true
	if n := hostVFCount(t, dpu); n != 0 {
		t.Fatalf("initial VF count: %d", n)
	}
	// Activating saved NUM_OF_VFS on the host must not require a DPU reset.
	host.ConfigureHostFunctions(hp, false, true, MaxVFs, [6]byte{2, 1, 2, 3, 4, 0})
	host.enabled, host.initialized = true, true
	for i := range MaxVFs {
		host.vfEnabled[i] = true
	}
	vf, err := host.NewVF(MaxVFs-1, host.memory)
	if err != nil {
		t.Fatal(err)
	}
	defer vf.Close()
	exchangeHostFunctions(t, host, dpu, 3)
	if n := hostVFCount(t, dpu); n != MaxVFs {
		t.Fatalf("DPU lost host-only capacity activation: %d", n)
	}
}
func TestPFDisableRejectsAllEnabledVFs(t *testing.T) {
	m, _ := newTestModel(t)
	if err := m.DeclareVFs(MaxVFs); err != nil {
		t.Fatal(err)
	}
	m.enabled = true
	m.vfEnabled[15] = true
	if out := firmware(t, m, 0x105, make([]byte, 16), 12); out[0] != 6 || !m.enabled {
		t.Fatal("PF disabled with VF15 enabled")
	}
}

func TestNativeHostVFRepresentorForwarding(t *testing.T) {
	m, mem, _ := packetFixture(t)
	m.enabled = false
	hp := &hostFunctionPeers{id: "h", role: "host", connected: true, capacity: 128}
	dp := &hostFunctionPeers{id: "d", role: "dpu", connected: true, capacity: 128}
	hp.remote, dp.remote = dp, hp
	m.ConfigureHostFunctions(dp, true, true, MaxVFs, [6]byte{2, 1, 2, 3, 4, 0})
	m.enabled = true
	m.sfSupported = true
	m.switchID = 1
	m.hostFunctions.count, m.hostFunctions.desired = 6, 6
	link, sibling := &testLink{}, &testLink{}
	m.SetHostFunctionLink(6, link)
	m.SetHostFunctionLink(5, sibling)
	m.hostFunctions.ports[6].enabled = true
	fdb, group := switchTestTable(t, m, 4)
	switchTestRule(t, m, fdb, group, 0, 0xfffe, 7, 0, 6)
	switchTestRule(t, m, fdb, group, 1, 6, 0, 0, 0xfffe)
	frame := ethernetFrame()
	if ok, err := m.forwardSwitch(switchPacket{source: 0xfffe, sqn: 7, frame: frame}); err != nil || !ok {
		t.Fatalf("VF representor TX: %v", err)
	}
	if len(link.tx) != 1 || !bytes.Equal(link.tx[0], frame) || len(sibling.tx) != 0 {
		t.Fatal("VF representor TX isolation failed")
	}
	link.blocked = true
	c := &statistics.Collection{}
	m.SetStatistics(c)
	if ok, err := m.forwardSwitch(switchPacket{source: 0xfffe, sqn: 7, frame: frame}); err != nil || !ok {
		t.Fatalf("VF backpressure: consumed=%v error=%v", ok, err)
	}
	if got := c.Snapshot()["pf"]["queue_full_drops"]; got != 1 {
		t.Fatalf("VF backpressure was not dropped and counted: queue_full_drops=%d", got)
	}
	link.blocked = false
	td := mustCommand(t, m, 0x816, make([]byte, 16))
	in := make([]byte, 272)
	set(in[32:], "tirc", "transport_domain", uint64(td))
	set(in[32:], "tirc", "inline_rqn", 1)
	tir := mustCommand(t, m, 0x900, in)
	nic, nicGroup := switchTestTable(t, m, 0)
	switchTestRule(t, m, nic, nicGroup, 0, 6, 0, 2, tir)
	binary.BigEndian.PutUint32(mem.data[0x51000:], 2048)
	binary.BigEndian.PutUint32(mem.data[0x51004:], 0x144)
	binary.BigEndian.PutUint64(mem.data[0x51008:], 0x61000)
	binary.BigEndian.PutUint32(mem.data[0x30018:], 1)
	// Use the existing RX queue/DMA/CQ path, with the remote host source port.
	link.rx = append(link.rx, frame)
	if more, err := (packetWork{model: m, id: 6, kind: workHostReceive}).run(); err != nil || !more {
		t.Fatalf("host ingress: more=%v err=%v", more, err)
	}
	if _, err := (packetWork{model: m, kind: workSwitch}).run(); err != nil {
		t.Fatal(err)
	}
	if m.cqs[2].producer != 1 || !bytes.Equal(mem.data[0x61000:0x61000+len(frame)], frame) {
		t.Fatal("host VF frame missed the native representor RX queue")
	}
	query := make([]byte, 32)
	query[8], query[11] = 0x80, 6
	out := firmware(t, m, 0x770, query, 528)
	if out[0] != 0 || binary.BigEndian.Uint64(out[144:]) != 1 || binary.BigEndian.Uint64(out[160:]) != 1 {
		t.Fatalf("remote vport counters or backpressure accounting: %x", out[144:176])
	}
	query[11] = 5
	out = firmware(t, m, 0x770, query, 528)
	if out[0] != 0 || !allZero(out[16:]) {
		t.Fatal("remote counters crossed vports")
	}
}

func TestTrustedHostCanConfigureVFAndZeroTrustCannot(t *testing.T) {
	for _, trusted := range []bool{true, false} {
		host, _, _, _ := hostFunctionPair(t)
		host.hostFunctions.trusted = trusted
		host.enabled, host.initialized = true, true
		host.vfEnabled[0] = true
		vf, err := host.NewVF(0, host.memory)
		if err != nil {
			t.Fatal(err)
		}
		vf.enabled, vf.initialized = true, true
		in := make([]byte, 512)
		in[8] = 0x80
		in[11] = 1
		in[15] = 8
		mac := []byte{2, 4, 6, 8, 10, 12}
		copy(in[502:], mac)
		out := firmware(t, host, 0x755, in, 16)
		if trusted {
			if out[0] != 0 || !bytes.Equal(vf.port.mac[:], mac) {
				t.Fatalf("trusted host VF MAC: %x", out)
			}
		} else if out[0] != 3 || bytes.Equal(vf.port.mac[:], mac) {
			t.Fatal("zero-trust host configured another function")
		}
		vf.Close()
	}
}

func TestDPUVportPolicyRunsOnlyOnVFDMACallback(t *testing.T) {
	host, dpu, _, _ := hostFunctionPair(t)
	host.enabled, host.initialized = true, true
	dpu.enabled, dpu.initialized = true, true
	host.vfEnabled[0] = true
	vf, err := host.NewVF(0, host.memory)
	if err != nil {
		t.Fatal(err)
	}
	vf.enabled, vf.initialized = true, true
	vf.SetPacketLink(&testLink{})
	defer vf.Close()
	exchangeHostFunctions(t, host, dpu, 3)
	in := make([]byte, 16)
	in[8] = 0x80
	in[11] = 1
	in[15] = 0
	if out := firmware(t, dpu, 0x751, in, 16); out[0] != 0 {
		t.Fatalf("remote link policy: %x", out)
	}
	exchangeHostFunctions(t, host, dpu, 3)
	if vf.port.eswAdmin != 2 || !vf.pendingHostPolicy {
		t.Fatal("PF callback mutated VF state instead of notifying its owner")
	}
	if err := vf.HandleEvents(); err != nil {
		t.Fatal(err)
	}
	if vf.port.eswAdmin != 0 {
		t.Fatal("VF owner did not apply DPU policy")
	}
}

func TestHostPFVportPolicyDefersVFEventDMA(t *testing.T) {
	host, _, _, _ := hostFunctionPair(t)
	host.enabled, host.initialized = true, true
	host.vfEnabled[0] = true
	vf, err := host.NewVF(0, host.memory)
	if err != nil {
		t.Fatal(err)
	}
	defer vf.Close()
	vf.SetPacketLink(&testLink{})
	id := createTestEQ(t, vf)
	eq := vf.eqs[id]
	eq.mask[0] = 1 << 9
	in := make([]byte, 16)
	in[8] = 0x80
	in[11] = 1
	if out := firmware(t, host, 0x751, in, 16); out[0] != 0 {
		t.Fatalf("host VF link policy: %x", out)
	}
	if eq.producer != 0 || !vf.pendingPortChange {
		t.Fatal("PF callback performed VF event DMA")
	}
	if err := vf.HandleEvents(); err != nil {
		t.Fatal(err)
	}
	if eq.producer != 1 {
		t.Fatal("VF callback did not deliver the link-state event")
	}
}

func TestEswitchPolicyPreservesNICStateAndUnselectedFields(t *testing.T) {
	host, dpu, _, _ := hostFunctionPair(t)
	host.enabled, host.initialized = true, true
	dpu.enabled, dpu.initialized = true, true
	host.vfEnabled[0] = true
	vf, err := host.NewVF(0, host.memory)
	if err != nil {
		t.Fatal(err)
	}
	defer vf.Close()
	vf.enabled, vf.initialized = true, true
	vf.SetPacketLink(&testLink{})
	exchangeHostFunctions(t, host, dpu, 3)
	mac := [6]byte{2, 12, 34, 56, 78, 90}
	vf.SetMAC(mac)
	vf.port.vportAdmin = 0
	in := make([]byte, 16)
	in[8] = 0x80
	in[11] = 1
	in[15] = 0x20
	if out := firmware(t, dpu, 0x751, in, 16); out[0] != 0 {
		t.Fatalf("eswitch auto state: %x", out)
	}
	exchangeHostFunctions(t, host, dpu, 3)
	if err := vf.HandleEvents(); err != nil {
		t.Fatal(err)
	}
	exchangeHostFunctions(t, host, dpu, 3)
	if vf.port.mac != mac || vf.port.vportAdmin != 0 || vf.linkUp() {
		t.Fatal("eswitch policy changed NIC admin state or an unselected address")
	}
	if dpu.hostFunctions.ports[1].port.mac != mac {
		t.Fatal("link policy hid a later host MAC update")
	}
	if dpu.hostFunctions.policy[1] != 0 {
		t.Fatal("applied policy was not acknowledged by the function snapshot")
	}
}

func TestNativeHostWriteRechecksAuthorityAfterRevocation(t *testing.T) {
	host, _, _, _ := hostFunctionPair(t)
	trusted := true
	host.SetHostPrivilege(func() bool { return trusted })
	host.enabled, host.initialized = true, true
	host.vfEnabled[0] = true
	vf, err := host.NewVF(0, host.memory)
	if err != nil {
		t.Fatal(err)
	}
	defer vf.Close()
	vf.enabled, vf.initialized = true, true
	in := make([]byte, 512)
	in[8] = 0x80
	in[11] = 1
	in[15] = 8
	copy(in[502:], []byte{2, 4, 6, 8, 10, 12})
	if out := firmware(t, host, 0x755, in, 16); out[0] != 0 {
		t.Fatalf("granted write: %x", out)
	}
	trusted = false
	in[507] = 13
	if out := firmware(t, host, 0x755, in, 16); out[0] != 3 || vf.port.mac[5] != 12 {
		t.Fatal("native command retained revoked privilege")
	}
}

type observablePeers struct {
	list    []device.PeerInfo
	changes chan struct{}
}

func (p *observablePeers) List() []device.PeerInfo { return p.list }
func (p *observablePeers) TrySend(device.PeerID, []byte) device.SendResult {
	return device.SendQueued
}
func (p *observablePeers) TryReceive() (device.Message, bool) { return device.Message{}, false }
func (p *observablePeers) Subscribe() device.PeerSubscription {
	return observableSubscription{p.changes}
}

type observableSubscription struct{ changes chan struct{} }

func (s observableSubscription) Changes() <-chan struct{} { return s.changes }
func (s observableSubscription) Close()                   {}

// Regression: handleHostFunctions used to call peers.List() - and its
// fresh-slice allocation - on every single call, unconditionally. It must
// instead skip rechecking connectivity unless its subscription actually
// signals a change, while still catching a signaled change immediately.
func TestHandleHostFunctionsSkipsRecheckWithoutSubscriptionSignal(t *testing.T) {
	dpu, _ := newTestModel(t)
	if err := dpu.DeclareSFs(); err != nil {
		t.Fatal(err)
	}
	dpu.SetSwitchManager(0x0200000012345678)
	peers := &observablePeers{
		list:    []device.PeerInfo{{ID: "host", Port: "host", Connected: true}},
		changes: make(chan struct{}, 1),
	}
	peers.changes <- struct{}{} // PeerSubscription starts with one notification.
	dpu.ConfigureHostFunctions(peers, true, true, MaxVFs, [6]byte{2, 1, 2, 3, 4, 0})
	dpu.enabled, dpu.initialized = true, true

	if err := dpu.handleHostFunctions(); err != nil {
		t.Fatal(err)
	}
	if !dpu.hostFunctions.connected {
		t.Fatal("initial subscription signal must trigger the first recheck")
	}

	// The peer disconnects without a notification: handleHostFunctions must
	// not see it yet, proving it skipped peers.List() instead of always
	// calling it.
	peers.list = []device.PeerInfo{{ID: "host", Port: "host", Connected: false}}
	if err := dpu.handleHostFunctions(); err != nil {
		t.Fatal(err)
	}
	if !dpu.hostFunctions.connected {
		t.Fatal("handleHostFunctions rechecked connectivity without a subscription signal")
	}

	// Signal a change: now it must be picked up.
	peers.changes <- struct{}{}
	if err := dpu.handleHostFunctions(); err != nil {
		t.Fatal(err)
	}
	if dpu.hostFunctions.connected {
		t.Fatal("handleHostFunctions did not recheck connectivity after a subscription signal")
	}
}
