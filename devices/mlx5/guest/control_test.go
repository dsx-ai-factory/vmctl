// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package guest

import (
	"context"
	"encoding/binary"
	"errors"
	"github.com/nvidia-dev/vmctl/devices/mlx5/internal/testfs"
	"testing"
	"time"

	"github.com/nvidia-dev/vmctl/devices/mlx5/control"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/pkg/device"
)

type endpoint struct {
	id      device.PeerID
	port    string
	network map[device.PeerID]*endpoint
	queue   []device.Message
	full    bool
}

func (p *endpoint) List() []device.PeerInfo {
	var result []device.PeerInfo
	for _, peer := range p.network {
		if peer.id != p.id {
			result = append(result, device.PeerInfo{ID: peer.id, Port: peer.port, Connected: true})
		}
	}
	return result
}
func (p *endpoint) TrySend(to device.PeerID, data []byte) device.SendResult {
	if len(data) == 0 || len(data) > device.MaxMessageSize {
		return device.SendInvalid
	}
	if p.full {
		return device.SendFull
	}
	peer := p.network[to]
	if peer == nil {
		return device.SendUnauthorized
	}
	peer.queue = append(peer.queue, device.Message{From: p.id, Data: append([]byte(nil), data...)})
	return device.SendQueued
}
func (p *endpoint) TryReceive() (device.Message, bool) {
	if len(p.queue) == 0 {
		return device.Message{}, false
	}
	r := p.queue[0]
	p.queue = p.queue[1:]
	return r, true
}

type registers struct {
	mailbox *control.Mailbox
	tick    func() error
}

type oversizedResult struct{ Registers }

func (r oversizedResult) Read(offset uint64) (uint64, error) {
	if offset == control.Result {
		return 256 + uint64(device.SendQueued), nil
	}
	return r.Registers.Read(offset)
}

func TestBackendRejectsTruncatedTransportResult(t *testing.T) {
	r := newRig(t)
	client := registers{mailbox: r.mailboxes["dpu"]}
	if err := writeWire(client, control.Input, (control.Request{Operation: control.QueryMode, ID: 50}).Encode()); err != nil {
		t.Fatal(err)
	}
	if err := client.Write(control.Doorbell, control.Submit); err != nil {
		t.Fatal(err)
	}
	r.backend.registers = oversizedResult{r.backend.registers}
	err := r.backend.Step(t.Context())
	if err == nil || err.Error() != "Device control response could not be queued\n  system error: transport result 257" {
		t.Fatalf("oversized result: %v", err)
	}
}

func (r registers) Read(offset uint64) (uint64, error) {
	if r.tick != nil && offset == control.State {
		if err := r.tick(); err != nil {
			return 0, err
		}
	}
	return r.mailbox.Read(offset, 8), nil
}
func (r registers) Write(offset, value uint64) error { r.mailbox.Write(offset, value, 8); return nil }

type rig struct {
	store     *control.Store
	backend   *Backend
	mailboxes map[string]*control.Mailbox
	peers     map[device.PeerID]*endpoint
	path      device.FileSystem
}

func newRig(t *testing.T) *rig {
	t.Helper()
	r := &rig{path: testfs.New(t), mailboxes: map[string]*control.Mailbox{}, peers: map[device.PeerID]*endpoint{}}
	if err := control.Initialize(t.Context(), r.path, control.ZeroTrust); err != nil {
		t.Fatal(err)
	}
	var err error
	r.store, err = control.Open(t.Context(), r.path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := r.store.Close(); err != nil {
			t.Error(err)
		}
	})
	for _, port := range []string{"host", "dpu", "server"} {
		id := device.PeerID(port + "-attachment")
		r.peers[id] = &endpoint{id: id, port: port, network: r.peers}
		r.mailboxes[port], err = control.NewMailbox(port, r.peers[id])
		if err != nil {
			t.Fatal(err)
		}
	}
	r.backend, err = NewBackend(r.store, registers{mailbox: r.mailboxes["server"]})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func (r *rig) exchange(t *testing.T, port string, request control.Request) control.Response {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	response, err := Exchange(ctx, registers{mailbox: r.mailboxes[port], tick: func() error { return r.backend.Step(ctx) }}, request)
	if err != nil {
		t.Fatal(err)
	}
	return response
}

func TestSharedModeThroughThreeAttachments(t *testing.T) {
	r := newRig(t)
	// A guest cannot rewrite the authenticated caller register.
	r.mailboxes["host"].Write(control.Caller, uint64(control.DPU), 8)
	denied := r.exchange(t, "host", control.Request{Operation: control.SetMode, ID: 1, Mode: control.TrustedHost, Generation: 1})
	if denied.Status != control.Denied || denied.Generation != 1 {
		t.Fatalf("host escalation: %+v", denied)
	}
	accepted := r.exchange(t, "dpu", control.Request{Operation: control.SetMode, ID: 2, Mode: control.TrustedHost, Generation: 1})
	if accepted.Status != control.OK || accepted.Generation != 2 {
		t.Fatalf("DPU update: %+v", accepted)
	}
	query := r.exchange(t, "host", control.Request{Operation: control.QueryMode, ID: 3})
	if query.Snapshot != accepted.Snapshot {
		t.Fatalf("host sees different device: %+v", query)
	}
	for _, mailbox := range r.mailboxes {
		mailbox.Reset()
	}
	if err := r.store.Close(); err != nil {
		t.Fatal(err)
	}
	var err error
	r.store, err = control.Open(t.Context(), r.path)
	if err != nil {
		t.Fatal(err)
	}
	r.backend, err = NewBackend(r.store, registers{mailbox: r.mailboxes["server"]})
	if err != nil {
		t.Fatal(err)
	}
	query = r.exchange(t, "dpu", control.Request{Operation: control.QueryMode, ID: 4})
	if query.Snapshot != accepted.Snapshot {
		t.Fatalf("reset/restart lost device state: %+v", query)
	}
}

func TestBackpressureDoesNotApplyModeTwice(t *testing.T) {
	r := newRig(t)
	request := control.Request{Operation: control.SetMode, ID: 5, Mode: control.TrustedHost, Generation: 1}
	client := registers{mailbox: r.mailboxes["dpu"]}
	if err := writeWire(client, control.Input, request.Encode()); err != nil {
		t.Fatal(err)
	}
	if err := client.Write(control.Doorbell, control.Submit); err != nil {
		t.Fatal(err)
	}
	r.peers["server-attachment"].full = true
	for range 3 {
		if err := r.backend.Step(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	state, err := r.store.Query(t.Context())
	if err != nil || state.Generation != 2 {
		t.Fatalf("duplicate application: %+v, %v", state, err)
	}
	r.peers["server-attachment"].full = false
	if err := r.backend.Step(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := r.mailboxes["dpu"].Read(control.State, 8); got != control.Ready {
		t.Fatalf("client state: %d", got)
	}
	wire, err := readWire(client, control.Output)
	if err != nil {
		t.Fatal(err)
	}
	reply, valid := control.DecodeResponse(wire[:])
	if !valid || reply.Status != control.OK || reply.Generation != 2 {
		t.Fatalf("retry changed reply: %+v", reply)
	}
}

func TestMailboxRejectsForgedRepliesAndLateCompletions(t *testing.T) {
	r := newRig(t)
	client := registers{mailbox: r.mailboxes["host"]}
	request := control.Request{Operation: control.QueryMode, ID: 30}
	if err := writeWire(client, control.Input, request.Encode()); err != nil {
		t.Fatal(err)
	}
	if err := client.Write(control.Doorbell, control.Submit); err != nil {
		t.Fatal(err)
	}
	forged := (control.Response{Operation: control.QueryMode, ID: 30, Status: control.OK, Snapshot: control.Snapshot{Mode: control.TrustedHost, Generation: 900}}).Encode()
	r.peers["host-attachment"].queue = append(r.peers["host-attachment"].queue, device.Message{From: "dpu-attachment", Data: forged[:]})
	if got := r.mailboxes["host"].Read(control.State, 8); got != control.Busy {
		t.Fatalf("forged ACK accepted: %d", got)
	}
	if err := r.backend.Step(t.Context()); err != nil {
		t.Fatal(err)
	}
	r.mailboxes["host"].Reset()
	response := r.exchange(t, "host", control.Request{Operation: control.QueryMode, ID: 31})
	if response.ID != 31 || response.Mode != control.ZeroTrust {
		t.Fatalf("late completion reused: %+v", response)
	}
}

func TestControlTimeoutAndTerminalStorageFailure(t *testing.T) {
	r := newRig(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := Exchange(ctx, registers{mailbox: r.mailboxes["host"]}, control.Request{Operation: control.QueryMode, ID: 44})
	if !errors.Is(err, context.Canceled) || diagnostic.Primary(err).Code != diagnostic.CodeTimeout {
		t.Fatalf("timeout: %v", err)
	}
	if len(r.peers["server-attachment"].queue) != 0 {
		t.Fatal("canceled command submitted")
	}
	timeoutCtx, timeoutCancel := context.WithTimeout(t.Context(), 10*time.Millisecond)
	defer timeoutCancel()
	_, err = Exchange(timeoutCtx, registers{mailbox: r.mailboxes["host"]}, control.Request{Operation: control.QueryMode, ID: 45})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("deadline: %v", err)
	}
	if r.mailboxes["host"].Read(control.State, 8) != control.Idle {
		t.Fatal("timed-out mailbox cannot recover")
	}
	// Failed storage produces a terminal backend error, never a success reply.
	if err := r.store.Close(); err != nil {
		t.Fatal(err)
	}
	if err := r.backend.Step(t.Context()); err == nil {
		t.Fatal("storage failure concealed")
	}
	if got := r.mailboxes["host"].Read(control.State, 8); got != control.Idle {
		t.Fatalf("failed operation acknowledged: %d", got)
	}
}

func TestMailboxMalformedAndReadOnlyRegisters(t *testing.T) {
	r := newRig(t)
	m := r.mailboxes["host"]
	m.Write(control.Identity, 0, 8)
	m.Write(control.Attachment, uint64(control.DPU), 8)
	m.Write(control.Output, 0xffff, 8)
	if m.Read(control.Identity, 8) != control.Signature || m.Read(control.Attachment, 8) != uint64(control.Host) || m.Read(control.Output, 8) != 0 {
		t.Fatal("read-only register modified")
	}
	m.Write(control.Doorbell, control.Submit, 8)
	if m.Read(control.State, 8) != control.Fault || m.Read(control.Result, 8) != uint64(device.SendInvalid) {
		t.Fatal("malformed request queued")
	}
	m.Write(control.Doorbell, control.Acknowledge, 8)
	if m.Read(control.State, 8) != control.Idle {
		t.Fatal("fault not acknowledged")
	}
	// Partial buffer accesses preserve the wire byte order.
	m.Write(control.Input, 0x12345678, 4)
	if m.Read(control.Input, 2) != 0x5678 || m.Read(control.Input+2, 2) != 0x1234 {
		t.Fatal("partial MMIO byte order")
	}
	var expected [8]byte
	binary.LittleEndian.PutUint32(expected[:4], 0x12345678)
	if m.Read(control.Input, 8) != binary.LittleEndian.Uint64(expected[:]) {
		t.Fatal("partial MMIO clobbered adjacent bytes")
	}
}
