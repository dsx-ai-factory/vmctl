// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package packet transports Ethernet frames between native client functions and
// the DPU server. Authentication comes from peer membership, never frame bytes.
package packet

import (
	"bytes"
	"encoding/binary"
	"github.com/nvidia-dev/vmctl/devices/mlx5/management"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/pkg/device"
	"sync"
)

const MaxFrame = 1522

var magic = []byte{'M', 'L', 'X', '5', 'P', 'K', 'T', 1}

type Router struct {
	mu     sync.Mutex
	peers  device.Peers
	queues [4][]device.Message
}
type channel struct {
	router *Router
	index  int
}

func NewRouter(peers device.Peers) *Router    { return &Router{peers: peers} }
func (r *Router) Control() device.Peers       { return channel{r, 0} }
func (r *Router) Packets() device.Peers       { return channel{r, 1} }
func (r *Router) Management() device.Peers    { return channel{r, 2} }
func (r *Router) Configuration() device.Peers { return channel{r, 3} }
func (r *Router) Reset()                      { r.mu.Lock(); defer r.mu.Unlock(); r.queues = [4][]device.Message{} }
func (c channel) List() []device.PeerInfo     { return c.router.peers.List() }
func (c channel) TrySend(to device.PeerID, data []byte) device.SendResult {
	return c.router.peers.TrySend(to, data)
}
func (c channel) TryReceive() (device.Message, bool) {
	r := c.router
	r.mu.Lock()
	defer r.mu.Unlock()
	for range 64 {
		if len(r.queues[c.index]) > 0 {
			message := r.queues[c.index][0]
			r.queues[c.index][0] = device.Message{}
			r.queues[c.index] = r.queues[c.index][1:]
			return message, true
		}
		message, ok := r.peers.TryReceive()
		if !ok {
			break
		}
		index := 0
		if len(message.Data) >= 8 && bytes.Equal(message.Data[:8], magic) {
			index = 1
		} else if len(message.Data) >= 8 && string(message.Data[:8]) == "MLX5CFG1" {
			index = 3
		} else if management.IsMessage(message.Data) {
			index = 2
		}
		if len(r.queues[index]) < 128 {
			r.queues[index] = append(r.queues[index], message)
		}
	}
	return device.Message{}, false
}

func encode(function uint16, frame []byte) []byte {
	if len(frame) < 14 || len(frame) > MaxFrame || function > 63 {
		return nil
	}
	wire := make([]byte, 16+len(frame))
	copy(wire, magic)
	binary.LittleEndian.PutUint16(wire[8:10], function)
	binary.LittleEndian.PutUint16(wire[10:12], uint16(len(frame)&0xffff))
	copy(wire[16:], frame)
	return wire
}
func decode(wire []byte) (uint16, []byte, bool) {
	if len(wire) < 30 || len(wire) > 16+MaxFrame || !bytes.Equal(wire[:8], magic) || binary.LittleEndian.Uint32(wire[12:16]) != 0 {
		return 0, nil, false
	}
	fn := binary.LittleEndian.Uint16(wire[8:10])
	length := int(binary.LittleEndian.Uint16(wire[10:12]))
	if fn > 63 || length != len(wire)-16 {
		return 0, nil, false
	}
	return fn, wire[16:], true
}
func peerFor(peers device.Peers, port string) device.PeerID {
	var id device.PeerID
	for _, peer := range peers.List() {
		if peer.Port == port {
			if id != "" {
				return ""
			}
			id = peer.ID
		}
	}
	return id
}

type Client struct {
	peers    device.Peers
	function uint16
	closed   bool
	onClose  func()
}

func NewClient(peers device.Peers, function uint16) *Client {
	return &Client{peers: peers, function: function}
}
func (c *Client) TryTransmit(frame []byte) bool {
	if c.closed {
		return false
	}
	server := peerFor(c.peers, "server")
	if server == "" {
		return false
	}
	return c.peers.TrySend(server, encode(c.function, frame)) == device.SendQueued
}
func (c *Client) TryReceive() ([]byte, bool) {
	if c.closed {
		return nil, false
	}
	server := peerFor(c.peers, "server")
	for range 32 {
		message, ok := c.peers.TryReceive()
		if !ok {
			return nil, false
		}
		fn, frame, valid := decode(message.Data)
		if valid && message.From == server && fn == c.function {
			return frame, true
		}
	}
	return nil, false
}

func (c *Client) Close() {
	if !c.closed {
		c.closed = true
		if c.onClose != nil {
			c.onClose()
		}
	}
}

// Functions preserves packets for every active PCI function while one function
// polls the shared transport. Each function owns a bounded independent queue.
type Functions struct {
	peers  device.Peers
	active [64]bool
	queues [64][]device.Message
}

func NewFunctions(peers device.Peers) *Functions { return &Functions{peers: peers} }
func (f *Functions) Reset()                      { f.queues = [64][]device.Message{} }
func (f *Functions) Discard(function uint16) {
	if function < 64 {
		f.queues[function] = nil
	}
}
func (f *Functions) Open(function uint16) (*Client, error) {
	if function >= 64 || f.active[function] {
		return nil, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "Device packet function is unavailable or already open"}
	}
	f.active[function] = true
	c := NewClient(functionPeers{f, function}, function)
	c.onClose = func() { f.active[function] = false; f.queues[function] = nil }
	return c, nil
}

type functionPeers struct {
	owner    *Functions
	function uint16
}

func (p functionPeers) List() []device.PeerInfo { return p.owner.peers.List() }
func (p functionPeers) TrySend(to device.PeerID, data []byte) device.SendResult {
	return p.owner.peers.TrySend(to, data)
}
func (p functionPeers) TryReceive() (device.Message, bool) {
	f := p.owner
	server := peerFor(f.peers, "server")
	for range 64 {
		if len(f.queues[p.function]) != 0 {
			message := f.queues[p.function][0]
			f.queues[p.function][0] = device.Message{}
			f.queues[p.function] = f.queues[p.function][1:]
			return message, true
		}
		message, ok := f.peers.TryReceive()
		if !ok {
			break
		}
		function, _, valid := decode(message.Data)
		if valid && message.From == server && f.active[function] && len(f.queues[function]) < 128 {
			f.queues[function] = append(f.queues[function], message)
		}
	}
	return device.Message{}, false
}
