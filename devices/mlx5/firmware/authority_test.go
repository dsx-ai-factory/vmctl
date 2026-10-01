// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package firmware

import (
	"bytes"
	"github.com/nvidia-dev/vmctl/devices/mlx5/control"
	"github.com/nvidia-dev/vmctl/devices/mlx5/internal/testfs"
	"github.com/nvidia-dev/vmctl/devices/mlx5/packet"
	"github.com/nvidia-dev/vmctl/pkg/device"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type testPeer struct {
	id       device.PeerID
	roster   []device.PeerID
	network  map[device.PeerID]*testPeer
	incoming chan device.Message
	full     atomic.Bool
	offline  atomic.Bool
	mu       sync.Mutex
	watches  map[*testSubscription]bool
}

func (p *testPeer) List() []device.PeerInfo {
	var out []device.PeerInfo
	for _, id := range p.roster {
		if id != p.id {
			out = append(out, device.PeerInfo{ID: id, Port: string(id), Connected: !p.network[id].offline.Load()})
		}
	}
	return out
}
func (p *testPeer) TrySend(to device.PeerID, b []byte) device.SendResult {
	if p.full.Load() {
		return device.SendFull
	}
	other := p.network[to]
	if other == nil {
		return device.SendUnauthorized
	}
	select {
	case other.incoming <- device.Message{From: p.id, Data: bytes.Clone(b)}:
		other.notify()
		return device.SendQueued
	default:
		return device.SendFull
	}
}
func (p *testPeer) TryReceive() (device.Message, bool) {
	select {
	case m := <-p.incoming:
		return m, true
	default:
		return device.Message{}, false
	}
}
func testNetwork() map[device.PeerID]*testPeer {
	return testNetworkWithRoster("host", "dpu", "server")
}

// testNetworkWithRoster builds a network with an arbitrary peer set, so tests
// can exercise callers beyond the original fixed three-port membership.
func testNetworkWithRoster(roster ...device.PeerID) map[device.PeerID]*testPeer {
	n := map[device.PeerID]*testPeer{}
	for _, id := range roster {
		n[id] = &testPeer{id: id, roster: roster, network: n, incoming: make(chan device.Message, 128)}
	}
	return n
}
func until(t *testing.T, predicate func() bool) {
	t.Helper()
	// Durable initialization performs several fsyncs. Allow contention from
	// the recovery suite and race instrumentation on the same filesystem.
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		if predicate() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("device did not become ready")
}
func waitResponse(t *testing.T, p *testPeer) control.Response {
	t.Helper()
	var response control.Response
	until(t, func() bool {
		message, ok := p.TryReceive()
		if !ok {
			return false
		}
		var valid bool
		response, valid = control.DecodeResponse(message.Data)
		if !valid {
			t.Fatalf("bad response %x", message.Data)
		}
		return true
	})
	return response
}
func send(t *testing.T, p *testPeer, r control.Request) {
	t.Helper()
	b := r.Encode()
	if p.TrySend("server", b[:]) != device.SendQueued {
		t.Fatal("request not queued")
	}
}

func TestAuthorityOwnsStateWithoutGuestAndSurvivesReattachment(t *testing.T) {
	n := testNetwork()
	directory := testfs.New(t)
	a := startTestAuthority(t, directory, packet.NewRouter(n["server"]))
	t.Cleanup(func() {
		if err := a.Close(); err != nil {
			t.Error(err)
		}
	})
	until(t, func() bool { return a.Read(State, 8) == 1 })
	send(t, n["host"], control.Request{Operation: control.SetMode, ID: 1, Generation: 1, Mode: control.TrustedHost})
	if r := waitResponse(t, n["host"]); r.Status != control.Denied {
		t.Fatalf("host escalated: %+v", r)
	}
	n["server"].full.Store(true)
	send(t, n["dpu"], control.Request{Operation: control.SetMode, ID: 2, Generation: 1, Mode: control.TrustedHost})
	until(t, func() bool { return a.Read(Generation, 8) == 2 })
	time.Sleep(20 * time.Millisecond)
	if a.Read(Generation, 8) != 2 {
		t.Fatal("backpressure repeated mutation")
	}
	n["server"].full.Store(false)
	n["server"].notify()
	if r := waitResponse(t, n["dpu"]); r.Status != control.OK {
		t.Fatalf("DPU update: %+v", r)
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	// A fresh device process with no OS-local database restores the same state.
	a = startTestAuthority(t, directory, packet.NewRouter(n["server"]))
	until(t, func() bool { return a.Read(State, 8) == 1 })
	send(t, n["host"], control.Request{Operation: control.QueryMode, ID: 3})
	if r := waitResponse(t, n["host"]); r.Mode != control.TrustedHost || r.Generation != 2 {
		t.Fatalf("state lost: %+v", r)
	}
	if a.Read(Generation, 8) != 2 || a.Read(Mode, 8) != uint64(control.TrustedHost) {
		t.Fatal("OS snapshot differs")
	}
}

// TestAuthorityAnswersTheDPUsSecondPhysicalPort reproduces a bug found live:
// the second physical port ("dpu-b") is the same embedded management domain
// as "dpu", just a different PCI function on the same board, but the
// authority's caller-role lookup only recognized "host" and "dpu". A request
// from any other authenticated peer silently matched no role and was
// dropped without a reply, which on real hardware surfaced as mlxprivhost's
// "ICMD ICM not available" after its own request timed out — the peer
// connection itself was healthy throughout.
func TestAuthorityAnswersTheDPUsSecondPhysicalPort(t *testing.T) {
	n := testNetworkWithRoster("host", "dpu", "dpu-b", "server")
	a := startTestAuthority(t, testfs.New(t), packet.NewRouter(n["server"]))
	t.Cleanup(func() {
		if err := a.Close(); err != nil {
			t.Error(err)
		}
	})
	until(t, func() bool { return a.Read(State, 8) == 1 })
	send(t, n["dpu-b"], control.Request{Operation: control.SetMode, ID: 1, Generation: 1, Mode: control.TrustedHost})
	if r := waitResponse(t, n["dpu-b"]); r.Status != control.OK {
		t.Fatalf("dpu-b's request must be answered like dpu's: %+v", r)
	}
}

func TestAuthorityRejectsRepeatedStartAndLostState(t *testing.T) {
	n := testNetwork()
	directory := testfs.New(t)
	a := startTestAuthority(t, directory, packet.NewRouter(n["server"]))
	until(t, func() bool { return a.Read(State, 8) == 1 })
	if err := a.Start(directory, packet.NewRouter(n["server"])); err == nil {
		t.Fatal("authority started twice")
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	if err := directory.Remove(control.StateFile); err != nil {
		t.Fatal(err)
	}
	a = startTestAuthority(t, directory, packet.NewRouter(n["server"]))
	until(t, func() bool { return a.Read(State, 8) == 2 })
	if err := a.Close(); err == nil {
		t.Fatal("lost state silently initialized")
	}
}

func TestConfigurationClientWaitsForAuthorityAndActivatesOnce(t *testing.T) {
	n := testNetwork()
	c := NewClient(packet.NewRouter(n["host"]).Configuration(), true)
	if _, ready := c.Poll(); ready {
		t.Fatal("invented configuration")
	}
	a := startTestAuthority(t, testfs.New(t), packet.NewRouter(n["server"]))
	defer func() {
		if err := a.Close(); err != nil {
			t.Error(err)
		}
	}()
	var config *control.Configuration
	until(t, func() bool { var ready bool; config, ready = c.Poll(); return ready })
	if config.Effective.Functions() != 2 || config.Mode != control.ZeroTrust {
		t.Fatalf("configuration: %+v", config)
	}
	generation := config.Generation
	c.Reset()
	until(t, func() bool { var ready bool; config, ready = c.Poll(); return ready })
	if config.Generation != generation {
		t.Fatal("unchanged reset changed generation")
	}
}

func TestImportedStateCannotFallBackAfterDatabaseLoss(t *testing.T) {
	directory := testfs.New(t)
	path := directory
	if err := control.Initialize(t.Context(), path, control.TrustedHost); err != nil {
		t.Fatal(err)
	}
	n := testNetwork()
	a := startTestAuthority(t, directory, packet.NewRouter(n["server"]))
	until(t, func() bool { return a.Read(State, 8) == 1 })
	if a.Read(Generation, 8) != 1 || a.Read(Mode, 8) != uint64(control.TrustedHost) {
		t.Fatal("imported mode replaced")
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	if err := path.Remove(control.StateFile); err != nil {
		t.Fatal(err)
	}
	a = startTestAuthority(t, directory, packet.NewRouter(n["server"]))
	until(t, func() bool { return a.Read(State, 8) == 2 })
	if err := a.Close(); err == nil {
		t.Fatal("lost imported state was reinitialized")
	}
}

func startTestAuthority(t *testing.T, filesystem device.FileSystem, router *packet.Router) *Authority {
	t.Helper()
	authority := &Authority{}
	if err := authority.Start(filesystem, router); err != nil {
		t.Fatal(err)
	}
	return authority
}

type testSubscription struct {
	owner   *testPeer
	changed chan struct{}
}

func (s *testSubscription) Changes() <-chan struct{} { return s.changed }
func (s *testSubscription) Close() {
	s.owner.mu.Lock()
	defer s.owner.mu.Unlock()
	if s.owner.watches[s] {
		delete(s.owner.watches, s)
		close(s.changed)
	}
}
func (p *testPeer) Subscribe() device.PeerSubscription {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.watches == nil {
		p.watches = make(map[*testSubscription]bool)
	}
	s := &testSubscription{p, make(chan struct{}, 1)}
	p.watches[s] = true
	s.changed <- struct{}{}
	return s
}
func (p *testPeer) notify() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for s := range p.watches {
		select {
		case s.changed <- struct{}{}:
		default:
		}
	}
}

func TestNativePrivilegeTracksCommittedModeWithoutReset(t *testing.T) {
	network := testNetwork()
	authority := startTestAuthority(t, testfs.New(t), packet.NewRouter(network["server"]))
	defer func() {
		if err := authority.Close(); err != nil {
			t.Error(err)
		}
	}()
	client := NewClient(packet.NewRouter(network["host"]).Configuration(), true)
	until(t, func() bool { _, ready := client.Poll(); return ready })
	if client.Trusted() {
		t.Fatal("factory mode granted native host privileges")
	}
	send(t, network["dpu"], control.Request{Operation: control.SetMode, ID: 10, Generation: 1, Mode: control.TrustedHost})
	if r := waitResponse(t, network["dpu"]); r.Status != control.OK {
		t.Fatalf("grant: %+v", r)
	}
	until(t, client.Trusted)
	old := *client.current
	send(t, network["dpu"], control.Request{Operation: control.SetMode, ID: 11, Generation: 2, Mode: control.ZeroTrust})
	if r := waitResponse(t, network["dpu"]); r.Status != control.OK {
		t.Fatalf("revoke: %+v", r)
	}
	until(t, func() bool { return !client.Trusted() })
	// Neither an old authority reply nor another attachment can restore trust.
	stale := client.request
	stale.reply = true
	stale.config = old
	network["host"].incoming <- device.Message{From: "server", Data: stale.encode()}
	stale.config.Generation = 4
	network["host"].incoming <- device.Message{From: "dpu", Data: stale.encode()}
	if client.Trusted() {
		t.Fatal("stale or unauthenticated update restored privilege")
	}
	send(t, network["dpu"], control.Request{Operation: control.SetMode, ID: 12, Generation: 3, Mode: control.TrustedHost})
	if r := waitResponse(t, network["dpu"]); r.Status != control.OK {
		t.Fatalf("grant: %+v", r)
	}
	until(t, client.Trusted)
	network["server"].offline.Store(true)
	if client.Trusted() {
		t.Fatal("disconnected authority retained native host privilege")
	}
	network["server"].offline.Store(false)
	until(t, client.Trusted)
}
