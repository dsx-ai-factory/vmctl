// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package transport

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"

	"github.com/nvidia-dev/vmctl/pkg/device"
)

// TestSharedMemoryNegotiatedAndUsedEndToEnd exercises the full path through
// real Link/Peers instances over a real unix socket with TLS: negotiation
// after the handshake, and the actual data transfer through the ring
// instead of inline socket frames. The unit tests in sharedmem_test.go
// cover the ring's own correctness in isolation; this proves it is actually
// wired up and used, not just present and silently bypassed.
func TestSharedMemoryNegotiatedAndUsedEndToEnd(t *testing.T) {
	// vmctl's job, simulated here: pre-create and size the segment before
	// either peer's Config offers it.
	path := filepath.Join(t.TempDir(), "ring")
	const ringSize = 4096
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(ringHeaderSize + ringSize); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	shm := &SharedMemoryConfig{Path: path, Size: ringHeaderSize + ringSize}

	clientIdentity, serverIdentity := identityForTest(t, "client"), identityForTest(t, "server")
	clientIdentity.SharedMemory, serverIdentity.SharedMemory = shm, shm
	serverConfig, clientConfig := pairForTest(serverIdentity, clientIdentity)

	server := openPeersForTest(t, Configuration{Port: "server", Peers: []PeerConfig{serverConfig}})
	client := openPeersForTest(t, Configuration{Port: "client", Peers: []PeerConfig{clientConfig}})
	waitForTest(t, "peers connected", func() bool {
		return server.List()[0].Connected && client.List()[0].Connected
	})

	serverID := device.PeerID(serverIdentity.BindingID)
	payload := []byte("shared memory data path")
	if got := client.TrySend(serverID, payload); got != device.SendQueued {
		t.Fatalf("send=%v", got)
	}
	waitForTest(t, "message delivered", func() bool {
		message, ok := server.TryReceive()
		if !ok {
			return false
		}
		if string(message.Data) != string(payload) {
			t.Fatalf("delivered %q, want %q", message.Data, payload)
		}
		return true
	})

	// Confirm the ring was actually used, not silently bypassed: its write
	// cursor (the first 8 bytes of the segment) must have advanced past its
	// zero-initialized starting value.
	mem, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if binary.LittleEndian.Uint64(mem[:8]) == 0 {
		t.Fatal("shared memory ring write cursor never advanced: the socket path was used instead")
	}
}
