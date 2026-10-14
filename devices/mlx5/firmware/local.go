// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package firmware

import (
	"sync"

	"github.com/nvidia-dev/vmctl/devices/mlx5/packet"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/pkg/device"
)

// LocalAuthority keeps the DPU's own management requests off the peer wire.
// Only control channels enter this worker; packet and host-function channels
// remain owned by the frontend model. The local caller is always the DPU.
func LocalAuthority(remote *packet.Router, peers device.Peers, notifier device.Notifier) (*packet.Router, *packet.Router, error) {
	observable, ok := peers.(device.ObservablePeers)
	if !ok {
		return nil, nil, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "device authority requires peer notifications"}
	}
	l := &localControl{remote: remote, observable: observable, notifier: notifier, requests: make(chan device.Message, 64), replies: make(chan device.Message, 64)}
	authority := packet.NewRouter(localAuthorityPeer{l})
	l.authority = authority
	remote.SetNotifier(authorityWake{authority, notifier})
	client := packet.NewRouter(localClientPeer{l})
	client.SetNotifier(notifier)
	return authority, client, nil
}

type localControl struct {
	remote            *packet.Router
	observable        device.ObservablePeers
	notifier          device.Notifier
	authority         *packet.Router
	requests, replies chan device.Message
	mu                sync.Mutex
	next              int
}

const localCaller device.PeerID = "local-dpu"
const localServer device.PeerID = "local-authority"

type localAuthorityPeer struct{ *localControl }
type localClientPeer struct{ *localControl }

func (p localAuthorityPeer) Subscribe() device.PeerSubscription { return p.observable.Subscribe() }
func (p localAuthorityPeer) List() []device.PeerInfo {
	return p.AppendPeers(nil)
}
func (p localAuthorityPeer) AppendPeers(dst []device.PeerInfo) []device.PeerInfo {
	return append(device.AppendPeers(p.remote.Control(), dst), device.PeerInfo{ID: localCaller, Port: "dpu", Connected: true})
}
func (p localAuthorityPeer) TrySend(to device.PeerID, data []byte) device.SendResult {
	if to != localCaller {
		return p.remote.Control().TrySend(to, data)
	}
	if len(data) == 0 || len(data) > device.MaxMessageSize {
		return device.SendInvalid
	}
	select {
	case p.replies <- device.Message{From: localServer, Data: append([]byte(nil), data...)}:
		p.notifier.Notify()
		return device.SendQueued
	default:
		return device.SendFull
	}
}
func (p localAuthorityPeer) TryReceive() (device.Message, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	channels := []device.Peers{p.remote.Control(), p.remote.Management(), p.remote.Configuration()}
	for range 4 {
		index := p.next
		p.next = (p.next + 1) % 4
		if index == 3 {
			select {
			case m := <-p.requests:
				p.notifier.Notify()
				return m, true
			default:
			}
			continue
		}
		if m, ok := channels[index].TryReceive(); ok {
			return m, true
		}
	}
	return device.Message{}, false
}
func (p localClientPeer) List() []device.PeerInfo {
	return p.AppendPeers(nil)
}
func (p localClientPeer) AppendPeers(dst []device.PeerInfo) []device.PeerInfo {
	return append(dst, device.PeerInfo{ID: localServer, Port: "server", Connected: true})
}
func (p localClientPeer) TrySend(to device.PeerID, data []byte) device.SendResult {
	if to != localServer {
		return device.SendUnauthorized
	}
	if len(data) == 0 || len(data) > device.MaxMessageSize {
		return device.SendInvalid
	}
	select {
	case p.requests <- device.Message{From: localCaller, Data: append([]byte(nil), data...)}:
		p.authority.Notify()
		return device.SendQueued
	default:
		return device.SendFull
	}
}
func (p localClientPeer) TryReceive() (device.Message, bool) {
	select {
	case m := <-p.replies:
		p.authority.Notify()
		return m, true
	default:
		return device.Message{}, false
	}
}

// AuthorityPeers gives the consolidated host's control clients the same
// authority role as the legacy server, without changing packet peer roles.
func AuthorityPeers(peers device.Peers) device.Peers { return authorityPeers{peers} }

type authorityPeers struct{ device.Peers }

func (p authorityPeers) List() []device.PeerInfo {
	return p.AppendPeers(nil)
}
func (p authorityPeers) AppendPeers(dst []device.PeerInfo) []device.PeerInfo {
	start := len(dst)
	result := device.AppendPeers(p.Peers, dst)
	for i := start; i < len(result); i++ {
		if result[i].Port == "dpu" {
			result[i].Port = "server"
		}
	}
	return result
}

type authorityWake struct {
	authority *packet.Router
	frontend  device.Notifier
}

func (n authorityWake) Notify() { n.authority.Notify(); n.frontend.Notify() }
