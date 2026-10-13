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
	b := make([]byte, 104)
	copy(b, "MLX5CFG4")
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
	binary.LittleEndian.PutUint32(b[56:], f.config.DeviceID)
	copy(b[64:], f.config.Serial)
	copy(b[96:102], f.config.BaseMAC[:])
	return b
}
func decodeConfig(b []byte) (configFrame, bool) {
	f := configFrame{}
	if len(b) != 104 || string(b[:8]) != "MLX5CFG4" || b[16] > 1 || b[17] > 1 {
		return f, false
	}
	for _, v := range b[18:24] {
		if v != 0 {
			return f, false
		}
	}
	for _, v := range b[60:64] {
		if v != 0 {
			return f, false
		}
	}
	for _, v := range b[64+control.SerialLength : 96] {
		if v != 0 {
			return f, false
		}
	}
	f.id, f.reply, f.activate = binary.LittleEndian.Uint64(b[8:]), b[16] == 1, b[17] == 1
	if b[102] != 0 || b[103] != 0 {
		return f, false
	}
	copy(f.config.BaseMAC[:], b[96:102])
	if f.config.BaseMAC != ([6]byte{}) && !control.ValidFactoryMAC(f.config.BaseMAC) {
		return f, false
	}
	f.config.DeviceID = binary.LittleEndian.Uint32(b[56:])
	if f.reply {
		f.config.Serial = string(b[64 : 64+control.SerialLength])
	} else {
		for _, v := range b[64 : 64+control.SerialLength] {
			if v != 0 {
				return f, false
			}
		}
	}
	f.config.Generation = binary.LittleEndian.Uint64(b[24:])
	mode := binary.LittleEndian.Uint64(b[32:])
	f.config.Mode = control.Mode(mode & 0xffffffff)
	var savedOK, activeOK bool
	f.config.Saved, savedOK = control.PCIFromWord(binary.LittleEndian.Uint64(b[40:]))
	f.config.Effective, activeOK = control.PCIFromWord(binary.LittleEndian.Uint64(b[48:]))
	valid := f.id != 0 && savedOK && activeOK
	if f.reply {
		valid = valid && f.config.DeviceID != 0 && control.ValidSerial(f.config.Serial) && mode <= 2 && f.config.Mode.Valid() && f.config.Generation > 0 && f.config.Generation < 1<<63
	} else {
		valid = valid && f.config == (control.Configuration{})
	}
	return f, valid
}

// Client polls only during frontend callbacks. Reset obtains one new durable
// activation token; retries retain it. No default is invented while disconnected.
type Client struct {
	peerBuffer []device.PeerInfo
	peers      device.Peers
	host       bool
	request    configFrame
	sent       time.Time
	current    *control.Configuration
	connected  bool
	refresh    bool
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
	c.refresh = true
}
func (c *Client) Poll() (*control.Configuration, bool) {
	var server device.PeerID
	connected := false
	c.peerBuffer = device.AppendPeers(c.peers, c.peerBuffer[:0])
	for _, p := range c.peerBuffer {
		if p.Port == "server" {
			server = p.ID
			connected = p.Connected
		}
	}
	if connected != c.connected {
		c.connected, c.refresh, c.sent = connected, true, time.Time{}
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
		if valid && message.From == server && f.reply && f.id == c.request.id && f.activate == c.request.activate && (c.current == nil || f.config.Generation >= c.current.Generation) {
			c.current = &f.config
			c.refresh = false
		}
	}
	if c.current != nil && !c.refresh {
		return c.current, true
	}
	if time.Since(c.sent) >= time.Second {
		if c.peers.TrySend(server, c.request.encode()) == device.SendQueued {
			c.sent = time.Now()
		}
	}
	return c.current, c.current != nil
}

// Trusted consumes authority updates in the caller's frontend callback and
// denies protected writes while reconnecting or when the authority is absent.
func (c *Client) Trusted() bool {
	configuration, ready := c.Poll()
	return ready && c.connected && !c.refresh && configuration.Mode == control.TrustedHost
}

// Available reports live authority readiness, including reconnect refresh.
// Poll alone can return the last configuration while its peer is disconnected.
func (c *Client) Available() (*control.Configuration, bool) {
	configuration, ready := c.Poll()
	return configuration, ready && c.connected && !c.refresh
}
