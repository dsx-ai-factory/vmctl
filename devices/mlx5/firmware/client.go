// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package firmware

import (
	"encoding/binary"
	"time"

	"github.com/nvidia-dev/vmctl/devices/mlx5/control"
	"github.com/nvidia-dev/vmctl/pkg/device"
)

type configFrame struct {
	id              uint64
	reply, activate bool
	config          control.Configuration
}

func (f configFrame) encode() []byte {
	b := make([]byte, 64)
	copy(b, "MLX5CFG1")
	binary.LittleEndian.PutUint64(b[8:], f.id)
	if f.reply {
		b[16] = 1
	}
	if f.activate {
		b[17] = 1
	}
	binary.LittleEndian.PutUint64(b[24:], f.config.Generation)
	binary.LittleEndian.PutUint64(b[32:], uint64(f.config.Mode))
	binary.LittleEndian.PutUint64(b[40:], f.config.Saved.Word())
	binary.LittleEndian.PutUint64(b[48:], f.config.Effective.Word())
	return b
}
func decodeConfig(b []byte) (configFrame, bool) {
	f := configFrame{}
	if len(b) != 64 || string(b[:8]) != "MLX5CFG1" || b[16] > 1 || b[17] > 1 {
		return f, false
	}
	for _, v := range b[18:24] {
		if v != 0 {
			return f, false
		}
	}
	for _, v := range b[56:] {
		if v != 0 {
			return f, false
		}
	}
	f.id, f.reply, f.activate = binary.LittleEndian.Uint64(b[8:]), b[16] == 1, b[17] == 1
	f.config.Generation = binary.LittleEndian.Uint64(b[24:])
	mode := binary.LittleEndian.Uint64(b[32:])
	f.config.Mode = control.Mode(mode & 0xffffffff)
	var savedOK, activeOK bool
	f.config.Saved, savedOK = control.PCIFromWord(binary.LittleEndian.Uint64(b[40:]))
	f.config.Effective, activeOK = control.PCIFromWord(binary.LittleEndian.Uint64(b[48:]))
	valid := f.id != 0 && savedOK && activeOK
	if f.reply {
		valid = valid && mode <= 2 && f.config.Mode.Valid() && f.config.Generation > 0 && f.config.Generation < 1<<63
	} else {
		valid = valid && f.config == (control.Configuration{})
	}
	return f, valid
}

// Client polls only during frontend callbacks. Reset obtains one new durable
// activation token; retries retain it. No default is invented while disconnected.
type Client struct {
	peers   device.Peers
	host    bool
	request configFrame
	sent    time.Time
	current *control.Configuration
}

func NewClient(peers device.Peers, host bool) *Client {
	c := &Client{peers: peers, host: host}
	c.Reset()
	return c
}
func (c *Client) Reset() {
	id := uint64(time.Now().UnixNano())
	if id == c.request.id {
		id++
	}
	c.request = configFrame{id: id, activate: c.host}
	c.sent = time.Time{}
	c.current = nil
}
func (c *Client) Poll() (*control.Configuration, bool) {
	if c.current != nil {
		return c.current, true
	}
	var server device.PeerID
	for _, p := range c.peers.List() {
		if p.Port == "server" {
			server = p.ID
		}
	}
	if server == "" {
		return nil, false
	}
	for range 16 {
		message, ok := c.peers.TryReceive()
		if !ok {
			break
		}
		f, valid := decodeConfig(message.Data)
		if valid && message.From == server && f.reply && f.id == c.request.id && f.activate == c.request.activate {
			c.current = &f.config
			return c.current, true
		}
	}
	if time.Since(c.sent) >= time.Second {
		if c.peers.TrySend(server, c.request.encode()) == device.SendQueued {
			c.sent = time.Now()
		}
	}
	return nil, false
}
