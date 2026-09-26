// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package domain

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/nvidia-dev/vmctl/internal/devicecore/transport"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
)

// SharedMemorySegmentSize is the fixed size of the shared-memory ring vmctl
// offers to every peer pair, two-port or three-port alike. It is a generic
// transport tuning knob, not a per-device setting: devices never see or
// choose it, they only get the resulting handle through
// transport.Config.SharedMemory, and negotiation already falls back to the
// unix socket if it goes unused, missing, or a peer declines it.
const SharedMemorySegmentSize = 1 << 20 // 1 MiB

// SharedMemoryPairPath is the deterministic, store-independent location
// vmctl uses for the shared-memory segment backing one unordered pair of
// device peer identities. Three-port membership is never persisted - it is
// recomputed from identities on every load by HydrateLocalPeers, which has
// no filesystem context - so this depends only on the identities the pair
// already carries, exactly like the unix socket address already does, and
// lives under a fixed OS location instead of the caller-specific store
// directory a persisted policy (the two-port case) can use instead.
func SharedMemoryPairPath(deviceID, bindingA, bindingB string) string {
	first, second := bindingA, bindingB
	if second < first {
		first, second = second, first
	}
	digest := sha256.Sum256([]byte(deviceID + "\x00" + first + "\x00" + second))
	return filepath.Join(os.TempDir(), "vmctl-device-shm", fmt.Sprintf("%x", digest))
}

// HydrateLocalPeers derives three-port membership from durable identities.
// Pair devices retain their persisted policies, including cross-catalog peers.
// Each launch receives only its own private key and the other public identities.
func (d *VirtualDevice) HydrateLocalPeers() error {
	if len(d.Descriptor.Ports) != 3 {
		return nil
	}
	invalid := func(cause error) error {
		return &diagnostic.Error{Code: diagnostic.CodeCorrupt, Summary: "local device membership is invalid", Fields: []diagnostic.Field{{Label: "device ID", Value: d.ID}}, Cause: cause}
	}
	if d.ID == "" || len(d.Ports) != 3 {
		return invalid(nil)
	}
	names, bindings := make(map[string]bool), make(map[string]bool)
	for _, p := range d.Ports {
		c := p.Policy
		_, declared := d.Descriptor.Ports[p.Name]
		if p.Name == "" || !declared || names[p.Name] || p.BindingID == "" || bindings[p.BindingID] ||
			c.Port != p.Name || c.BindingID != p.BindingID || c.PeerID != "" || len(c.PeerCertificate) != 0 || c.Network != "" || c.Address != "" || c.Server || p.Offer != "" {
			return invalid(nil)
		}
		names[p.Name], bindings[p.BindingID] = true, true
	}
	for i := range d.Ports {
		p := &d.Ports[i]
		p.Peers, p.PeerIDs = nil, nil
		for _, other := range d.Ports {
			if other.Name == p.Name {
				continue
			}
			c := p.Policy
			c.PeerID, c.PeerCertificate = other.BindingID, other.Policy.Certificate
			first, second := c.BindingID, c.PeerID
			c.Server = first < second
			if !c.Server {
				first, second = second, first
			}
			// The unordered pair has one short, stable Linux abstract socket. Its
			// listener role is unrelated to the model's client/server port roles.
			digest := sha256.Sum256([]byte(d.ID + "\x00" + first + "\x00" + second))
			c.Network, c.Address = "unix", fmt.Sprintf("@vmctl-device-%x", digest)
			if !d.SharedMemoryDisabled {
				c.SharedMemory = &transport.SharedMemoryConfig{Path: SharedMemoryPairPath(d.ID, c.BindingID, c.PeerID), Size: d.ResolvedSharedMemoryBytes()}
			}
			p.Peers = append(p.Peers, transport.PeerConfig{Port: other.Name, Transport: c})
			p.PeerIDs = append(p.PeerIDs, other.BindingID)
		}
		slices.SortFunc(p.Peers, func(a, b transport.PeerConfig) int { return strings.Compare(a.Port, b.Port) })
		slices.Sort(p.PeerIDs)
		if err := (transport.Configuration{Port: p.Name, Peers: p.Peers}).Validate(); err != nil {
			return invalid(err)
		}
	}
	return nil
}
