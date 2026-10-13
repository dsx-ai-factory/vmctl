// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"encoding/binary"
	"errors"

	"github.com/nvidia-dev/vmctl/pkg/device"
)

// hostFunctions exchanges runtime state between the two PCI frontends. The host
// owns PCI presence and HCA state; the embedded manager owns remote vport policy.
// All access runs on the owning frontend thread, including guest DMA and EQs.
// No filesystem, background worker, or polling timer is involved.
type hostFunctions struct {
	peers      device.Peers
	peerBuffer []device.PeerInfo
	// subscription reports when peer membership or connectivity might have
	// changed, so handleHostFunctions can skip peers.List()'s allocation on
	// every call and only recheck when something actually happened.
	// subscribeAttempted is set on the first attempt regardless of outcome,
	// so an unobservable peers only falls back to checking every call
	// once, not repeatedly.
	subscription       device.PeerSubscription
	subscribeAttempted bool
	peer               device.PeerID
	connected          bool
	dirty              bool
	hello              bool
	total              uint16
	count              uint16
	reported           uint16
	desired            uint16
	barrier            bool
	ports              [MaxVFs + 1]*Model
	links              [MaxVFs + 1]PacketLink
	policy             [MaxVFs + 1]uint32
	policyDirty        [MaxVFs + 1]bool
	gate               bool
	gateDirty          bool
	trusted            bool
	pending            [][]byte
}

// SetHostPrivilege binds the existing firmware authority to native PF writes.
// It runs only on the frontend thread and must not block.
func (m *Model) SetHostPrivilege(check func() bool) { m.hostPrivilege = check }

func (m *Model) hostTrusted() bool {
	if m.hostPrivilege != nil {
		return m.hostPrivilege()
	}
	return m.hostFunctions != nil && m.hostFunctions.trusted
}

// ConfigureHostFunctions connects the host PF and embedded switch manager.
// The host's PCI capacity and MAC prefix come from activated device state.
// The DPU reserves the hardware maximum so a host-only restart can activate a
// larger saved VF count without resetting the embedded manager.
func (m *Model) ConfigureHostFunctions(peers device.Peers, embedded, trusted bool, total uint16, mac [6]byte) {
	if m.enabled || m.parent != nil {
		return
	}
	if embedded {
		total = MaxVFs
	}
	if h := m.hostFunctions; h != nil {
		h.total, h.trusted = min(total, MaxVFs), trusted
		m.caps = m.maximumCaps()
		m.hostFunctionsChanged()
		return
	}
	h := &hostFunctions{peers: peers, total: min(total, MaxVFs), dirty: true, hello: true, gate: true, trusted: trusted}
	m.hostFunctions, m.embedded = h, embedded
	for i := range h.ports {
		p := &Model{initialized: true, remoteHostPort: true}
		p.initPort()
		address := mac
		address[5] = byte(i)
		p.SetMAC(address)
		h.ports[i] = p
	}
	m.caps = m.maximumCaps()
	m.hostFunctionsChanged()
}

// SetHostFunctionLink joins a remote host function to the existing FDB. Its
// packets are consumed by the DPU owner; this never borrows host or VF DMA.
func (m *Model) SetHostFunctionLink(function uint16, link PacketLink) {
	if m.embedded && m.hostFunctions != nil && function <= MaxVFs {
		m.hostFunctions.links[function] = link
		m.hostFunctions.ports[function].link = link
	}
}

func (m *Model) managerVport() uint16 {
	if m.embedded {
		return 0xfffe
	}
	return 0
}

func (m *Model) hostFunctionsChanged() {
	owner := m
	if m.parent != nil && m.sf == nil {
		owner = m.parent
	}
	if h := owner.hostFunctions; h != nil {
		h.dirty = true
		if owner.notifier != nil {
			owner.notifier.Notify()
		}
	}
}

func (m *Model) hostFunctionCount() uint16 {
	// ENABLE_HCA completes for the entire requested set before PCI attachment.
	// Publish at the first attachment; withdraw only after the last VF closes.
	attached := false
	for _, vf := range m.vfs {
		attached = attached || vf != nil
	}
	if !attached {
		return 0
	}
	var count uint16
	for i, enabled := range m.vfEnabled {
		if enabled {
			count = uint16(i + 1)
		}
	}
	return count
}

func (m *Model) setHostFunctionCount(count uint16) error {
	h := m.hostFunctions
	h.desired = count
	if h.barrier {
		return nil
	}
	next := count
	if h.count != 0 && h.count != count {
		for function := uint16(1); function <= h.count; function++ {
			m.discardHostFunction(function)
		}
	}
	// Preserve Linux's 0 -> N / N -> 0 lifecycle for a set it has queried.
	// Before first discovery, coalesced events must expose the latest set:
	// the driver may not yet have registered its function-change handler.
	if h.reported != 0 && h.reported != count {
		next = 0
		h.barrier = true
	}
	if h.count == next {
		return nil
	}
	h.count = next
	return m.postEvent(0x0e, [32]byte{})
}

func (m *Model) discardHostFunction(function uint16) {
	if link, ok := m.hostFunctions.links[function].(interface{ Discard() }); ok {
		link.Discard()
	}
	m.discardSFPackets(function)
}

func (m *Model) queryHostFunctions(in, out []byte) error {
	if len(in) != 16 {
		out[0] = 0x50
		return nil
	}
	if len(out) < 128 {
		out[0] = 0x51
		return nil
	}
	if !m.embedded || m.hostFunctions == nil {
		out[0] = 2
		return nil
	}
	if !allZero(in[6:]) {
		out[0] = 3
		return nil
	}
	h := m.hostFunctions
	h.reported = h.count
	binary.BigEndian.PutUint16(out[18:], h.count)
	binary.BigEndian.PutUint16(out[20:], h.total)
	if !h.gate {
		out[17] |= 1
	}
	h.barrier = false
	if h.count == 0 && h.desired != 0 {
		h.count = h.desired
		return m.postEvent(0x0e, [32]byte{})
	}
	return nil
}

func hostFrame(kind byte) []byte {
	b := make([]byte, 16)
	copy(b, "MLX5HST1")
	b[8] = kind
	return b
}

func portFrame(kind byte, function int, port *Model) []byte {
	b := append(hostFrame(kind), port.port.context[:]...)
	b[9], b[10] = byte(function&0xff), port.port.eswAdmin
	if port.remoteHostPort {
		b[10] = port.port.vportAdmin
	}
	if port.enabled && port.initialized {
		b[11] = 1
	}
	return b
}

func (m *Model) handleHostFunctions() error {
	h := m.hostFunctions
	if h == nil {
		return nil
	}
	if !m.embedded && m.hostPrivilege != nil {
		h.trusted = m.hostTrusted()
	}
	if !h.subscribeAttempted {
		h.subscribeAttempted = true
		if obs, ok := h.peers.(device.ObservablePeers); ok {
			h.subscription = obs.Subscribe()
		}
	}
	recheck := h.subscription == nil
	if h.subscription != nil {
		select {
		case <-h.subscription.Changes():
			recheck = true
		default:
		}
	}
	var result error
	if recheck {
		role := "dpu"
		if m.embedded {
			role = "host"
		}
		var peer device.PeerID
		connected := false
		h.peerBuffer = device.AppendPeers(h.peers, h.peerBuffer[:0])
		for _, p := range h.peerBuffer {
			if p.Port == role {
				if peer != "" {
					peer = ""
					connected = false
					break
				}
				peer, connected = p.ID, p.Connected
			}
		}
		if peer != h.peer || connected != h.connected {
			h.peer, h.connected, h.hello, h.dirty = peer, connected, true, true
			h.pending = nil
			if m.embedded {
				for function := range h.ports {
					h.ports[function].enabled = false
					m.discardHostFunction(uint16(function))
				}
				result = errors.Join(result, m.setHostFunctionCount(0))
				for i, mask := range h.policy {
					h.policyDirty[i] = mask != 0
				}
				h.gateDirty = true
			}
		}
	}
	for budget := 0; budget < 64; budget++ {
		message, ok := h.peers.TryReceive()
		if !ok {
			break
		}
		b := message.Data
		if !h.connected || message.From != h.peer || len(b) < 16 || string(b[:8]) != "MLX5HST1" || (b[8] != 3 && !allZero(b[12:16])) {
			continue
		}
		switch b[8] {
		case 0:
			if len(b) == 16 && allZero(b[9:]) {
				h.dirty = true
				if m.embedded {
					for i, mask := range h.policy {
						h.policyDirty[i] = mask != 0
					}
					h.gateDirty = true
				}
			}
		case 1:
			if m.embedded && len(b) == 16 && uint16(b[9]) <= h.total && allZero(b[10:]) {
				result = errors.Join(result, m.setHostFunctionCount(uint16(b[9])))
			}
		case 2:
			if m.embedded && len(b) == 272 && uint16(b[9]) <= h.total && b[10] <= 2 && b[11] <= 1 {
				p := h.ports[b[9]]
				if p.enabled && b[11] == 0 {
					m.discardHostFunction(uint16(b[9]))
				}
				changed := !bytes.Equal(p.port.context[246:252], b[262:268])
				previous := p.port
				copy(p.port.context[:], b[16:])
				copy(p.port.context[4:8], previous.context[4:8])
				copy(p.port.mac[:], b[262:268])
				p.port.vportAdmin = b[10]
				mask := h.policy[b[9]]
				if mask&1 != 0 {
					if p.port.vportAdmin == previous.vportAdmin {
						mask &^= 1
					} else {
						p.port.vportAdmin = previous.vportAdmin
					}
				}
				if mask&8 != 0 {
					if p.port.mac == previous.mac {
						mask &^= 8
					} else {
						p.SetMAC(previous.mac)
					}
				}
				for name, flag := range map[string]uint32{"mtu": 0x40, "node_guid": 0x200, "port_guid": 0x100} {
					if mask&flag != 0 {
						wanted := get(previous.context[:], "nic_vport_context", name)
						if get(p.port.context[:], "nic_vport_context", name) == wanted {
							mask &^= flag
						} else {
							set(p.port.context[:], "nic_vport_context", name, wanted)
						}
					}
				}
				h.policy[b[9]] = mask

				p.enabled = b[11] == 1
				if changed {
					result = errors.Join(result, m.notifyHostVport(uint16(b[9])))
				}
			}
		case 3:
			if !m.embedded && len(b) == 272 && uint16(b[9]) <= h.total && b[10] <= 2 && b[11] <= 1 && binary.LittleEndian.Uint32(b[12:16]) & ^uint32(0x349) == 0 {
				p := h.ports[b[9]]
				copy(p.port.context[:], b[16:])
				copy(p.port.mac[:], b[262:268])
				p.port.vportAdmin = b[10]
				h.policy[b[9]] = binary.LittleEndian.Uint32(b[12:16])
				target := m
				if b[9] != 0 {
					target = m.vfs[b[9]-1]
				}
				if target != nil {
					target.pendingHostPolicy = true
					if target.notifier != nil {
						target.notifier.Notify()
					}
				}
				h.dirty = true
			}
		case 4:
			if !m.embedded && len(b) == 16 && b[9] <= 1 && allZero(b[10:]) {
				h.gate = b[9] == 1
				if !h.gate {
					// Retire packets before a subsequent gate-open message can
					// coalesce this transition. No VF DMA is performed here.
					m.discardLinkPackets()
					for _, vf := range m.vfs {
						if vf != nil {
							vf.discardLinkPackets()
						}
					}
				}
				if m.notifier != nil {
					m.notifier.Notify()
				}
			}
		}
		if budget == 63 && m.notifier != nil {
			m.notifier.Notify()
		}
	}
	if !h.connected {
		return result
	}
	send := func(b []byte) bool { return h.peers.TrySend(h.peer, b) == device.SendQueued }
	if h.hello {
		if !send(hostFrame(0)) {
			return result
		}
		h.hello = false
	}
	if m.embedded {
		if h.gateDirty {
			b := hostFrame(4)
			if h.gate {
				b[9] = 1
			}
			if !send(b) {
				return result
			}
			h.gateDirty = false
		}
		for i, dirty := range h.policyDirty {
			if dirty {
				frame := portFrame(3, i, h.ports[i])
				binary.LittleEndian.PutUint32(frame[12:16], h.policy[i])
				if !send(frame) {
					return result
				}
				h.policyDirty[i] = false
			}
		}
	} else {
		if len(h.pending) == 0 && h.dirty {
			b := hostFrame(1)
			b[9] = byte(m.hostFunctionCount() & 0xff)
			h.pending = append(h.pending, b)
			for i := 0; i <= int(h.total); i++ {
				p := h.ports[i]
				if i == 0 {
					p = m
				} else if m.vfs[i-1] != nil {
					p = m.vfs[i-1]
				}
				h.pending = append(h.pending, portFrame(2, i, p))
			}
			h.dirty = false
		}
		for len(h.pending) != 0 {
			if !send(h.pending[0]) {
				return result
			}
			h.pending[0] = nil
			h.pending = h.pending[1:]
		}
		if h.dirty && m.notifier != nil {
			m.notifier.Notify()
		}
	}

	return result
}

func (m *Model) applyHostPolicy(target *Model, function uint16) error {
	h := m.hostFunctions
	if h == nil || h.policy[function] == 0 {
		return nil
	}
	wasUp := target.linkUp()
	policy := h.ports[function].port
	mask := h.policy[function]
	if mask&1 != 0 {
		target.port.eswAdmin = policy.vportAdmin
	}
	if mask&8 != 0 {
		target.SetMAC(policy.mac)
	}
	for name, flag := range map[string]uint32{"mtu": 0x40, "node_guid": 0x200, "port_guid": 0x100} {
		if mask&flag != 0 {
			set(target.port.context[:], "nic_vport_context", name, get(policy.context[:], "nic_vport_context", name))
		}
	}
	target.hostFunctionsChanged()
	return target.notifyPortChange(wasUp)
}

func (m *Model) notifyHostVport(function uint16) error {
	port := m.hostFunctions.ports[function]
	if get(port.port.context[:], "nic_vport_context", "arm_change_event") == 0 {
		return nil
	}
	set(port.port.context[:], "nic_vport_context", "arm_change_event", 0)
	var data [32]byte
	binary.BigEndian.PutUint16(data[2:4], function)
	return m.postEvent(0x0d, data)
}
