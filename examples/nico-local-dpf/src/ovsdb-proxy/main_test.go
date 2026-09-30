// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"golang.org/x/sys/unix"
)

const insertVF = `{"id":9007199254740993,"method":"transact","extra":{"future":12345678901234567890},"params":["Open_vSwitch",{"op":"insert","table":"Interface","uuid-name":"vf","row":{"name":"pf0vf3","type":"dpdk","mtu_request":9216,"options":["map",[]],"external_ids":["map",[["owner","native"]]]}},{"op":"insert","table":"Port","row":{"name":"pf0vf3","interfaces":["set",[["named-uuid","vf"]]]}},{"op":"mutate","table":"Bridge","where":[["name","==","br-sfc"]],"mutations":[["ports","insert",["set",[["named-uuid","port"]]]]]}]}`

func testVF(name string) (bool, error) { return name == "pf0vf3", nil }

func decode(t *testing.T, value []byte) any {
	t.Helper()
	decoder := json.NewDecoder(bytes.NewReader(value))
	decoder.UseNumber()
	var result any
	if err := decoder.Decode(&result); err != nil {
		t.Fatal(err)
	}
	return result
}

func TestOnlyModeledVFProviderChanges(t *testing.T) {
	got, err := rewrite([]byte(insertVF), testVF)
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Replace(insertVF, `"type":"dpdk"`, `"type":"system"`, 1)
	if !reflect.DeepEqual(decode(t, got), decode(t, []byte(want))) {
		t.Fatalf("changed something other than VF provider:\n%s", got)
	}
	// Deleting and recreating a VF must translate again, not depend on boot
	// precreation, cached UUIDs, or a fake ownership flag preventing deletion.
	deletion := `{"id":2,"method":"transact","params":["Open_vSwitch",{"op":"delete","table":"Port","where":[["name","==","pf0vf3"]]}]}`
	for _, request := range []string{deletion, insertVF} {
		got, err := rewrite([]byte(request), testVF)
		if err != nil {
			t.Fatal(err)
		}
		want := strings.Replace(request, `"type":"dpdk"`, `"type":"system"`, 1)
		if !reflect.DeepEqual(decode(t, got), decode(t, []byte(want))) {
			t.Fatalf("lifecycle operation changed: %s", got)
		}
	}
}

func TestUnrelatedRequestsAreByteIdentical(t *testing.T) {
	for _, request := range []string{
		strings.ReplaceAll(insertVF, "pf0vf3", "p0"),
		strings.ReplaceAll(insertVF, "pf0vf3", "pf0vf4"),
		strings.ReplaceAll(insertVF, `"dpdk"`, `"system"`),
		strings.ReplaceAll(insertVF, `"Open_vSwitch"`, `"Other_DB"`),
		strings.ReplaceAll(insertVF, `"Interface"`, `"Other_Table"`),
		strings.ReplaceAll(insertVF, `"insert"`, `"update"`),
		`{ "method": "monitor", "id": 5, "params": ["Open_vSwitch",null,{}] }`,
		`{"method":"echo","params":["keepalive"],"id":6}`,
		`{"result":["keepalive"],"error":null,"id":6}`,
	} {
		got, err := rewrite([]byte(request), testVF)
		if err != nil || string(got) != request {
			t.Fatalf("request was not opaque: %s, %v", got, err)
		}
	}
}

func TestIdentityRequiresOwnedKernelVeth(t *testing.T) {
	for _, tc := range []struct {
		link linkIdentity
		want bool
	}{
		{linkIdentity{"pf0vf3", "nico-vf-link:dpu:host0:0:3", "veth"}, true},
		{linkIdentity{"pf1vf127", "nico-vf-link:dpu:host0:1:127", "veth"}, true},
		{linkIdentity{"pf0vf0", "nico-vf-link:dpu:host0:0:0", "veth"}, true},
		{linkIdentity{"pf0vf99", "nico-vf-link:dpu:host0:0:99", "veth"}, true},
		{linkIdentity{"pf0vf100", "nico-vf-link:dpu:host0:0:100", "veth"}, true},
		{linkIdentity{"pf0vf119", "nico-vf-link:dpu:host0:0:119", "veth"}, true},
		{linkIdentity{"pf0vf120", "nico-vf-link:dpu:host0:0:120", "veth"}, true},
		{linkIdentity{"pf0vf3", "", "veth"}, false},
		{linkIdentity{"pf0vf3", "nico-vf-link:host:host0:0:3", "veth"}, false},
		{linkIdentity{"pf0vf3", "nico-vf-link:dpu:host0:1:3", "veth"}, false},
		{linkIdentity{"pf0vf3", "nico-vf-link:dpu::0:3", "veth"}, false},
		{linkIdentity{"pf0vf3", "nico-vf-link:dpu:host0:0:3", "physical"}, false},
		{linkIdentity{"pf0vf3x", "nico-vf-link:dpu:host0:0:3", "veth"}, false},
		{linkIdentity{"pf0vf03", "nico-vf-link:dpu:host0:0:3", "veth"}, false},
		{linkIdentity{"pf2vf3", "nico-vf-link:dpu:host0:2:3", "veth"}, false},
		{linkIdentity{"pf0vf128", "nico-vf-link:dpu:host0:0:128", "veth"}, false},
	} {
		if got := ownedVF(tc.link); got != tc.want {
			t.Errorf("ownedVF(%+v)=%t, want %t", tc.link, got, tc.want)
		}
	}
	data := make([]byte, 12)
	binary.NativeEndian.PutUint16(data[0:2], 9)
	binary.NativeEndian.PutUint16(data[2:4], unix.IFLA_INFO_KIND)
	copy(data[4:], "veth\x00")
	if kind, err := linkKind(data); err != nil || kind != "veth" {
		t.Fatalf("netlink kind=%q error=%v", kind, err)
	}
	if _, err := linkKind([]byte{1}); !errors.Is(err, syscall.EINVAL) {
		t.Fatalf("malformed netlink did not fail: %v", err)
	}
	if owned, err := modeledVF("pf0vf999999"); err != nil || owned {
		t.Fatalf("kernel lookup of absent VF=%t, %v", owned, err)
	}
}

func TestLookupFailureNeverForwardsTransaction(t *testing.T) {
	denied := failure("Cannot read kernel VF identity", "pf0vf3", syscall.EPERM)
	var forwarded bytes.Buffer
	err := requests(strings.NewReader(insertVF), &forwarded, func(string) (bool, error) { return false, denied })
	if !errors.Is(err, syscall.EPERM) || forwarded.Len() != 0 {
		t.Fatalf("lookup failure forwarded data or lost cause: %q, %v", forwarded.String(), err)
	}
	want := "Cannot read kernel VF identity\n  endpoint: pf0vf3\n  system error: operation not permitted"
	if err.Error() != want {
		t.Fatalf("diagnostic=%q, want %q", err, want)
	}
	if err := requests(strings.NewReader(`{"method":`), &forwarded, testVF); err == nil {
		t.Fatal("truncated protocol accepted")
	} else {
		var diagnosticErr *diagnostic.Error
		if !errors.As(err, &diagnosticErr) || diagnosticErr.Code != diagnostic.CodeCorrupt {
			t.Fatalf("unclassified protocol error: %v", err)
		}
	}
}

type byteReader struct{ io.Reader }

func (r byteReader) Read(p []byte) (int, error) { return r.Reader.Read(p[:1]) }

func TestFragmentedConcatenatedRequests(t *testing.T) {
	ping := `{"method":"echo","params":["x"],"id":2}`
	var output bytes.Buffer
	if err := requests(byteReader{strings.NewReader(insertVF + ping)}, &output, testVF); err != nil {
		t.Fatal(err)
	}
	decoder := json.NewDecoder(&output)
	for _, expected := range []string{strings.Replace(insertVF, `"type":"dpdk"`, `"type":"system"`, 1), ping} {
		var raw json.RawMessage
		if err := decoder.Decode(&raw); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(decode(t, raw), decode(t, []byte(expected))) {
			t.Fatalf("framing/rewrite mismatch: %s", raw)
		}
	}
}

func pipe(t *testing.T) (net.Conn, net.Conn) {
	t.Helper()
	a, b := net.Pipe()
	for _, conn := range []net.Conn{a, b} {
		if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := closeConnection(conn); err != nil {
				t.Error(err)
			}
		})
	}
	return a, b
}

func TestNativeRepliesAndNotificationsAreOpaque(t *testing.T) {
	client, proxyClient := pipe(t)
	server, proxyServer := pipe(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- relay(ctx, proxyClient, proxyServer, testVF) }()
	payload := `{"id":9007199254740993,"result":[{"error":"constraint violation","details":"native failure"}],"error":null}` +
		`{"method":"update","params":[null,{"Interface":{"uuid":{"new":{"type":"system","ofport":-1}}}}],"id":null}`
	written := make(chan error, 1)
	go func() { _, err := io.WriteString(server, payload); written <- err }()
	got := make([]byte, len(payload))
	if _, err := io.ReadFull(client, got); err != nil {
		t.Fatal(err)
	}
	if string(got) != payload {
		t.Fatalf("native response changed: %s", got)
	}
	if err := <-written; err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancellation not propagated: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("relay leaked workers after cancellation")
	}
}

func TestPeerDisconnectStopsBothDirections(t *testing.T) {
	for _, serverFirst := range []bool{false, true} {
		client, proxyClient := pipe(t)
		server, proxyServer := pipe(t)
		done := make(chan error, 1)
		go func() { done <- relay(context.Background(), proxyClient, proxyServer, testVF) }()
		peer := client
		if serverFirst {
			peer = server
		}
		if err := closeConnection(peer); err != nil {
			t.Fatal(err)
		}
		select {
		case err := <-done:
			if err != nil && !errors.Is(err, io.ErrClosedPipe) {
				t.Fatal(err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("peer disconnect left a blocked worker")
		}
	}
}

func TestSocketViewPreservesNativeAndRestarts(t *testing.T) {
	root := t.TempDir()
	view, native := filepath.Join(root, "view"), filepath.Join(root, "native")
	if err := os.Mkdir(native, 0700); err != nil {
		t.Fatal(err)
	}
	if err := prepareView(view, native); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: filepath.Join(native, "br-sfc.mgmt"), Net: "unix"})
		if err != nil {
			t.Fatal(err)
		}
		connection, err := net.Dial("unix", filepath.Join(view, "br-sfc.mgmt"))
		if err != nil {
			t.Fatal(err)
		}
		if err := closeConnection(connection); err != nil {
			t.Fatal(err)
		}
		if err := listener.Close(); err != nil {
			t.Fatal(err)
		}
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: filepath.Join(view, "db.sock"), Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	listener.SetUnlinkOnClose(false)
	if err := prepareView(view, native); err == nil {
		t.Error("replaced live proxy socket")
	}
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	if err := prepareView(view, native); err != nil {
		t.Fatalf("stale socket restart: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(view, "db.sock")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stale socket survived: %v", err)
	}
	if err := os.WriteFile(filepath.Join(view, "db.sock"), []byte("foreign"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := prepareView(view, native); err == nil {
		t.Fatal("removed a non-socket file")
	}
}

func TestNativeUplinkProviderAndIdentity(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"p0", "p1"} {
		dir := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Join(dir, "device"), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("/drivers/mlx5_core", filepath.Join(dir, "device/driver")); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "phys_port_name"), []byte("p0\n"), 0600); err != nil {
			t.Fatal(err)
		}
		owned, err := nativeUplink(root, name)
		if err != nil || !owned {
			t.Fatalf("uplink %s: %t %v", name, owned, err)
		}
		request := strings.ReplaceAll(insertVF, "pf0vf3", name)
		request = strings.Replace(request, `["map",[]]`, `["map",[["dpdk-devargs","0000:03:00.0"]]]`, 1)
		got, err := rewrite([]byte(request), func(n string) (bool, error) { return nativeUplink(root, n) })
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Contains(got, []byte(`"type":"system"`)) || bytes.Contains(got, []byte("dpdk-devargs")) {
			t.Fatalf("bad software uplink: %s", got)
		}
		if err := os.WriteFile(filepath.Join(dir, "phys_port_name"), []byte("pf0vf0\n"), 0600); err != nil {
			t.Fatal(err)
		}
		owned, err = nativeUplink(root, name)
		if err != nil || owned {
			t.Fatalf("foreign port accepted: %t %v", owned, err)
		}
	}
}
