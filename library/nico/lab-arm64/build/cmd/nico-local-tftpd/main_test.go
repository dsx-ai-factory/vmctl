// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"encoding/binary"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestParseReadRequestNegotiatesBoundedOptions(t *testing.T) {
	packet := append([]byte{0, opReadRequest}, []byte("ipxe.efi\x00octet\x00blksize\x006544\x00tsize\x000\x00")...)
	request, err := parseReadRequest(packet)
	if err != nil {
		t.Fatal(err)
	}
	if request.filename != "ipxe.efi" || request.blockSize != maxBlockSize || len(request.options) != 2 {
		t.Fatalf("request = %+v", request)
	}
}

func TestServeRequestTransfersFile(t *testing.T) {
	root := t.TempDir()
	want := bytes.Repeat([]byte("arm64-ipxe"), 80)
	if err := os.WriteFile(filepath.Join(root, "ipxe.efi"), want, 0o644); err != nil {
		t.Fatal(err)
	}
	server, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	client, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	rootHandle, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := rootHandle.Close(); err != nil {
			t.Error(err)
		}
	})

	request := append([]byte{0, opReadRequest}, []byte("ipxe.efi\x00octet\x00blksize\x00512\x00tsize\x000\x00")...)
	go serveRequest(client.LocalAddr().(*net.UDPAddr), request, rootHandle)

	packet := make([]byte, 2048)
	count, transfer, err := client.ReadFromUDP(packet)
	if err != nil {
		t.Fatal(err)
	}
	if binary.BigEndian.Uint16(packet[:count]) != opOptionAck {
		t.Fatalf("first opcode = %d", binary.BigEndian.Uint16(packet[:count]))
	}
	acknowledge(t, client, transfer, 0)

	var got []byte
	for block := uint16(1); ; block++ {
		count, source, err := client.ReadFromUDP(packet)
		if err != nil {
			t.Fatal(err)
		}
		if binary.BigEndian.Uint16(packet[:count]) != opData || binary.BigEndian.Uint16(packet[2:count]) != block {
			t.Fatalf("unexpected data packet for block %d", block)
		}
		got = append(got, packet[4:count]...)
		acknowledge(t, client, source, block)
		if count-4 < 512 {
			break
		}
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("received %d bytes, want %d", len(got), len(want))
	}
}

func TestServeRequestRejectsSymlinkOutsideRoot(t *testing.T) {
	parent := t.TempDir()
	rootPath := filepath.Join(parent, "root")
	if err := os.Mkdir(rootPath, 0o755); err != nil {
		t.Fatal(err)
	}
	secretPath := filepath.Join(parent, "secret")
	if err := os.WriteFile(secretPath, []byte("must not be served"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secretPath, filepath.Join(rootPath, "escape")); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := root.Close(); err != nil {
			t.Error(err)
		}
	})
	client, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if err := client.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}

	request := append([]byte{0, opReadRequest}, []byte("escape\x00octet\x00")...)
	go serveRequest(client.LocalAddr().(*net.UDPAddr), request, root)
	packet := make([]byte, 64)
	count, _, err := client.ReadFromUDP(packet)
	if err != nil {
		t.Fatal(err)
	}
	if count < 4 || binary.BigEndian.Uint16(packet[:count]) != opError {
		t.Fatalf("response = %v, want TFTP error", packet[:count])
	}
}

func acknowledge(t *testing.T, connection *net.UDPConn, server *net.UDPAddr, block uint16) {
	t.Helper()
	packet := []byte{0, opAcknowledgment, 0, 0}
	binary.BigEndian.PutUint16(packet[2:], block)
	if _, err := connection.WriteToUDP(packet, server); err != nil {
		t.Fatal(err)
	}
}
