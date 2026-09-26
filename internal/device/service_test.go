// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package device

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nvidia-dev/vmctl/internal/devicecore/transport"
	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/internal/state"
	devapi "github.com/nvidia-dev/vmctl/pkg/device"
)

func testService(t *testing.T) (Service, domain.VirtualDevice) {
	t.Helper()
	store := state.MustNew(t.TempDir())
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	source := t.TempDir()
	if err := os.WriteFile(filepath.Join(source, "device.json"), []byte(`{"abi":2,"name":"simple","ports":{"left":{"pci":{"vendor_id":4660,"device_id":4592,"class_id":2176,"revision":255},"bars":[4096]},"right":{"pci":{"vendor_id":4660,"device_id":4592,"class_id":2176,"revision":255},"bars":[4096]}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	s := Service{Store: store, Build: func(_ context.Context, _ string, path string) error {
		return os.WriteFile(path, []byte("test-artifact"), 0600)
	}}
	d, err := s.Ensure(t.Context(), "lab", "simple0", source, 0, false)
	if err != nil {
		t.Fatal(err)
	}
	return s, d
}

func policyFor(t *testing.T, d domain.VirtualDevice, port string) transport.Config {
	t.Helper()
	for _, p := range d.Ports {
		if p.Name == port {
			return p.Policy
		}
	}
	t.Fatal("missing port", port)
	return transport.Config{}
}

func waitFor(t *testing.T, description string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("timed out:", description)
}

func openLink(t *testing.T, config transport.Config) *transport.Link {
	t.Helper()
	link, err := transport.Open(config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := link.Close(); err != nil {
			t.Error(err)
		}
	})
	return link
}

func TestLocalPeerTransportOrderAndReconnect(t *testing.T) {
	_, d := testService(t)
	left := openLink(t, policyFor(t, d, "left"))
	rightConfig := policyFor(t, d, "right")
	right, err := transport.Open(rightConfig)
	if err != nil {
		t.Fatal(err)
	}
	closed := false
	t.Cleanup(func() {
		if !closed {
			if err := right.Close(); err != nil {
				t.Error(err)
			}
		}
	})
	waitFor(t, "local authentication", func() bool { return left.Connected() && right.Connected() })
	for i := range 64 {
		if left.TrySend([]byte{byte(i)}) != devapi.SendQueued {
			t.Fatal("send rejected", i)
		}
	}
	waitFor(t, "ordered receive", func() bool { return right.Pending() == 64 })
	for i := range 64 {
		data, ok := right.TryReceive()
		if !ok || len(data) != 1 || data[0] != byte(i) {
			t.Fatalf("out-of-order message %d: %v", i, data)
		}
	}
	if err := right.Close(); err != nil {
		t.Fatal(err)
	}
	closed = true
	waitFor(t, "disconnect", func() bool { return !left.Connected() })
	if left.TrySend([]byte("offline")) != devapi.SendDisconnected {
		t.Fatal("accepted offline write")
	}
	right = openLink(t, rightConfig)
	waitFor(t, "reconnect", func() bool { return left.Connected() && right.Connected() })
	if right.Pending() != 0 {
		t.Fatal("replayed messages from previous connection")
	}
}

func TestWrongPeerRejectedBeforeDeviceReceivesData(t *testing.T) {
	_, d := testService(t)
	leftConfig := policyFor(t, d, "left")
	left := openLink(t, leftConfig)
	wrong, err := identity("right")
	if err != nil {
		t.Fatal(err)
	}
	wrong.PeerID, wrong.PeerCertificate = leftConfig.BindingID, leftConfig.Certificate
	wrong.Network, wrong.Address = "unix", leftConfig.Address
	tc, err := wrong.TLS()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := net.Dial("unix", leftConfig.Address)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := raw.Close(); err != nil {
			t.Error(err)
		}
	}()
	conn := tls.Client(raw, tc)
	if err := conn.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	// TLS 1.3 can report client handshake completion before the server's rejection.
	if err := conn.HandshakeContext(t.Context()); err == nil {
		var b [1]byte
		if _, err := conn.Read(b[:]); err == nil {
			t.Fatal("unauthorized TLS peer remained connected")
		}
	}
	if left.Connected() || left.Pending() != 0 {
		t.Fatal("unauthorized peer reached the device channel")
	}
	// Client-side rejection can precede the listener finishing its handshake.
	// A valid exchange proves the listener recovered and completes rejection
	// processing before cleanup cancels it.
	right := openLink(t, policyFor(t, d, "right"))
	waitFor(t, "authorized peer after rejection", func() bool { return left.Connected() && right.Connected() })
	if right.TrySend([]byte("authorized")) != devapi.SendQueued {
		t.Fatal("authorized send failed after rejection")
	}
	waitFor(t, "authorized payload after rejection", func() bool { return left.Pending() == 1 })
	data, ok := left.TryReceive()
	if !ok || string(data) != "authorized" {
		t.Fatalf("incorrect authorized payload after rejection: %q", data)
	}
}

func TestCrossHostPairingAndBindingPersistence(t *testing.T) {
	a, ad := testService(t)
	b, bd := testService(t)
	// Separate catalogs deliberately use identical stack/device names.
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	offer, err := a.Offer(t.Context(), "lab/simple0:left", address, address)
	if err != nil {
		t.Fatal(err)
	}
	response, err := b.Accept(t.Context(), "lab/simple0:right", offer)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Complete(t.Context(), "lab/simple0:left", response); err != nil {
		t.Fatal(err)
	}
	if err := a.Complete(t.Context(), "lab/simple0:left", response); err == nil {
		t.Fatal("replayed completion accepted")
	}
	ad, err = a.Resolve(t.Context(), ad.ID)
	if err != nil {
		t.Fatal(err)
	}
	bd, err = b.Resolve(t.Context(), bd.ID)
	if err != nil {
		t.Fatal(err)
	}
	left := openLink(t, policyFor(t, ad, "left"))
	right := openLink(t, policyFor(t, bd, "right"))
	waitFor(t, "TCP peer authentication", func() bool { return left.Connected() && right.Connected() })
	if left.TrySend([]byte("cross-host")) != devapi.SendQueued {
		t.Fatal("send failed")
	}
	waitFor(t, "TCP payload", func() bool { return right.Pending() == 1 })
	data, ok := right.TryReceive()
	if !ok || string(data) != "cross-host" {
		t.Fatal("incorrect payload")
	}
	m := domain.Machine{ID: "machine-one", Name: "host0", Stack: "lab", State: domain.MachineStopped, Devices: []domain.DeviceAttachment{{Name: "simple", DeviceID: ad.ID, Source: ad.Name, Port: "left", Library: ad.Library}}}
	if err := a.Store.Add(t.Context(), m); err != nil {
		t.Fatal(err)
	}
	duplicate := m
	duplicate.ID = "machine-two"
	duplicate.Name = "host1"
	if err := a.Store.Add(t.Context(), duplicate); err == nil {
		t.Fatal("duplicate port binding accepted")
	}
	if _, err := a.Offer(t.Context(), "lab/simple0:left", address, address); err == nil {
		t.Fatal("reconfigured attached authorization")
	}
	if err := a.RemoveStack(t.Context(), "lab"); err == nil {
		t.Fatal("removed an attached device")
	}
	if err := a.Store.Close(); err != nil {
		t.Fatal(err)
	}
	loaded, err := a.Store.Resolve(t.Context(), m.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Devices) != 1 || loaded.Devices[0].Policy.PeerID != policyFor(t, bd, "right").BindingID {
		t.Fatal("binding or authorization did not survive reopen")
	}
	encoded, err := json.Marshal(loaded)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "private_key") || strings.Contains(string(encoded), "certificate") {
		t.Fatal("machine inspection leaks launch credentials")
	}
	if _, err := a.Store.Remove(t.Context(), m.ID); err != nil {
		t.Fatal(err)
	}
	if err := a.RemoveStack(t.Context(), "lab"); err != nil {
		t.Fatal(err)
	}
}

func TestPairingRejectsWrongRoleAndResponse(t *testing.T) {
	a, _ := testService(t)
	b, _ := testService(t)
	c, _ := testService(t)
	offer, err := a.Offer(t.Context(), "lab/simple0:left", "127.0.0.1:41414", "127.0.0.1:41414")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.Accept(t.Context(), "lab/simple0:left", offer); err == nil {
		t.Fatal("same-role pairing accepted")
	}
	response, err := b.Accept(t.Context(), "lab/simple0:right", offer)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Offer(t.Context(), "lab/simple0:left", "127.0.0.1:41415", "127.0.0.1:41415"); err != nil {
		t.Fatal(err)
	}
	if err := c.Complete(t.Context(), "lab/simple0:left", response); err == nil {
		t.Fatal("unrelated response accepted")
	}
	if err := a.Cancel(t.Context(), "lab/simple0:left"); err != nil {
		t.Fatal(err)
	}
	if err := a.Complete(t.Context(), "lab/simple0:left", response); err == nil {
		t.Fatal("cancelled offer completed")
	}
}

func TestEnsureUsesDeclaredSharedMemorySize(t *testing.T) {
	store := state.MustNew(t.TempDir())
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	source := t.TempDir()
	if err := os.WriteFile(filepath.Join(source, "device.json"), []byte(`{"abi":2,"name":"simple","ports":{"left":{"pci":{"vendor_id":4660,"device_id":4592,"class_id":2176,"revision":255},"bars":[4096]},"right":{"pci":{"vendor_id":4660,"device_id":4592,"class_id":2176,"revision":255},"bars":[4096]}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	s := Service{Store: store, Build: func(_ context.Context, _ string, path string) error {
		return os.WriteFile(path, []byte("test-artifact"), 0600)
	}}
	const declared = 8192
	d, err := s.Ensure(t.Context(), "lab", "simple0", source, declared, false)
	if err != nil {
		t.Fatal(err)
	}
	left := policyFor(t, d, "left")
	if left.SharedMemory == nil || left.SharedMemory.Size != declared {
		t.Fatalf("shared memory size = %+v, want %d bytes", left.SharedMemory, declared)
	}
	info, err := os.Stat(left.SharedMemory.Path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() != declared {
		t.Fatalf("backing file size = %d, want %d", info.Size(), declared)
	}
	if _, err := s.Ensure(t.Context(), "lab", "simple0", source, declared*2, false); err == nil || err.Error() != "device declaration changed\n  hint: run 'vm stack down' before rebuilding the device" {
		t.Fatalf("changed shared memory size was not rejected as a declaration change: %v", err)
	}
}

func TestEnsureDisablesSharedMemoryEntirely(t *testing.T) {
	store := state.MustNew(t.TempDir())
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	source := t.TempDir()
	if err := os.WriteFile(filepath.Join(source, "device.json"), []byte(`{"abi":2,"name":"simple","ports":{"left":{"pci":{"vendor_id":4660,"device_id":4592,"class_id":2176,"revision":255},"bars":[4096]},"right":{"pci":{"vendor_id":4660,"device_id":4592,"class_id":2176,"revision":255},"bars":[4096]}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	s := Service{Store: store, Build: func(_ context.Context, _ string, path string) error {
		return os.WriteFile(path, []byte("test-artifact"), 0600)
	}}
	d, err := s.Ensure(t.Context(), "lab", "simple0", source, 0, true)
	if err != nil {
		t.Fatal(err)
	}
	if left := policyFor(t, d, "left"); left.SharedMemory != nil {
		t.Fatalf("shared memory offered despite disable_shared_memory: %+v", left.SharedMemory)
	}
	if _, err := os.Stat(sharedMemoryPath(filepath.Join(store.Dir(), "devices", d.ID))); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("backing file created despite disable_shared_memory: %v", err)
	}
	if _, err := s.Ensure(t.Context(), "lab", "simple0", source, 0, false); err == nil {
		t.Fatal("re-enabling shared memory on an existing device was not rejected as a declaration change")
	}
}

func TestCancelRestoresSharedMemoryHandle(t *testing.T) {
	s, d := testService(t)
	before := policyFor(t, d, "left")
	if before.SharedMemory == nil {
		t.Fatal("two-port device did not offer shared memory")
	}
	if _, err := s.Offer(t.Context(), "lab/simple0:left", "127.0.0.1:41416", "127.0.0.1:41416"); err != nil {
		t.Fatal(err)
	}
	offered, err := s.Resolve(t.Context(), d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if policyFor(t, offered, "left").SharedMemory != nil {
		t.Fatal("cross-host tcp offer kept a same-host shared-memory handle")
	}
	if err := s.Cancel(t.Context(), "lab/simple0:left"); err != nil {
		t.Fatal(err)
	}
	restored, err := s.Resolve(t.Context(), d.ID)
	if err != nil {
		t.Fatal(err)
	}
	after := policyFor(t, restored, "left")
	if after.Network != "unix" || after.SharedMemory == nil || *after.SharedMemory != *before.SharedMemory {
		t.Fatalf("cancel did not restore the original shared-memory handle: %+v", after)
	}
}

func TestPairingRejectsStaleAuthorizationUpdate(t *testing.T) {
	s, d := testService(t)
	p := d.Ports[0]
	first := p.Policy
	first.Address = "@first-authorization"
	if err := s.Store.SetDevicePeer(t.Context(), d.ID, p.Name, "", "", p.Policy, first); err != nil {
		t.Fatal(err)
	}
	second := p.Policy
	second.Address = "@stale-authorization"
	err := s.Store.SetDevicePeer(t.Context(), d.ID, p.Name, "", "", p.Policy, second)
	want := "device pairing changed during operation\n  hint: inspect the device and retry"
	if err == nil || err.Error() != want {
		t.Fatalf("error=%v; want %s", err, want)
	}
}

func TestPairingInputDiagnostics(t *testing.T) {
	for _, tt := range []struct{ input, want string }{
		{"", "device pairing token is invalid"},
		{"unrecognized.token", "device pairing token is invalid"},
	} {
		_, err := DecodeToken(tt.input)
		if err == nil || err.Error() != tt.want {
			t.Fatalf("error=%v; want %s", err, tt.want)
		}
	}
	s, _ := testService(t)
	_, err := s.Accept(t.Context(), "lab/simple0", "unrecognized.token")
	if err == nil || err.Error() != "device pairing token is invalid" {
		t.Fatalf("error=%v", err)
	}
	err = s.Cancel(t.Context(), "lab/simple0:left")
	if err == nil || err.Error() != "device has no pending pairing offer" {
		t.Fatalf("error=%v", err)
	}
}
