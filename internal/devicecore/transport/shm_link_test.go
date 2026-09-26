// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package transport

import (
	"encoding/binary"
	"fmt"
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

	// Confirm the ring was actually used, not silently bypassed: the
	// client's write cursor must have advanced past its zero-initialized
	// starting value. The client is not the Server role, so per
	// splitSharedRingPair it writes the segment's second half, not its
	// first: the write cursor to check is at that half's offset 0, not the
	// whole segment's.
	mem, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	half := len(mem) / 2
	if binary.LittleEndian.Uint64(mem[half : half+8]) == 0 {
		t.Fatal("shared memory ring write cursor never advanced: the socket path was used instead")
	}
}

// TestSharedMemoryBidirectionalTrafficDoesNotRace sends a stream of
// messages in both directions at once over one negotiated shared-memory
// session. A Link is duplex - both peers send and receive concurrently -
// but a sharedRing is single-producer single-consumer: sharing one ring
// both ways would mean both processes writing (and reading) the same
// cursors, racing and corrupting each other's frames. This is the
// regression test for that bug: it fails (under -race, or on a corrupted
// or missing delivery) without splitSharedRingPair's per-direction rings,
// and passes with them.
func TestSharedMemoryBidirectionalTrafficDoesNotRace(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ring")
	const ringSize = 8192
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
	clientID := device.PeerID(clientIdentity.BindingID)
	const messagesPerDirection = 500

	go func() {
		for i := 0; i < messagesPerDirection; i++ {
			payload := []byte(fmt.Sprintf("client->server %d", i))
			for client.TrySend(serverID, payload) != device.SendQueued {
			}
		}
	}()
	go func() {
		for i := 0; i < messagesPerDirection; i++ {
			payload := []byte(fmt.Sprintf("server->client %d", i))
			for server.TrySend(clientID, payload) != device.SendQueued {
			}
		}
	}()

	receivedAtServer, receivedAtClient := 0, 0
	waitForTest(t, "all messages delivered both directions", func() bool {
		for {
			message, ok := server.TryReceive()
			if !ok {
				break
			}
			want := fmt.Sprintf("client->server %d", receivedAtServer)
			if string(message.Data) != want {
				t.Fatalf("server received %q out of order or corrupted, want %q", message.Data, want)
			}
			receivedAtServer++
		}
		for {
			message, ok := client.TryReceive()
			if !ok {
				break
			}
			want := fmt.Sprintf("server->client %d", receivedAtClient)
			if string(message.Data) != want {
				t.Fatalf("client received %q out of order or corrupted, want %q", message.Data, want)
			}
			receivedAtClient++
		}
		return receivedAtServer == messagesPerDirection && receivedAtClient == messagesPerDirection
	})
}
