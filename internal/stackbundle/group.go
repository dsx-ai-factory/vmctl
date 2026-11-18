// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES.
// SPDX-License-Identifier: MIT
package stackbundle

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"github.com/NVIDIA/vmctl/internal/domain"
	"github.com/NVIDIA/vmctl/internal/identifier"
	"github.com/NVIDIA/vmctl/internal/identity"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const groupVersion = 4

// StackMember retains an additional stack's independent ownership and identity.
// It is private checkpoint metadata, never a stack YAML schema extension.
type StackMember struct {
	Registration domain.StackRegistration `json:"registration"`
	Key          *SnapshotKey             `json:"ssh_key,omitempty"`
	YAML         *File                    `json:"yaml,omitempty"`
}

func checkpointStacks(selector string) ([]string, error) {
	names := strings.Split(selector, ",")
	if len(names) > 8 {
		return nil, failure("checkpoint group has too many stacks", nil)
	}
	seen := map[string]bool{}
	for _, name := range names {
		if !validName(name) || seen[name] {
			return nil, failure("checkpoint stack selection is invalid", fmt.Errorf("stack %q", name))
		}
		seen[name] = true
	}
	return names, nil
}
func (b Bundle) members() []StackMember {
	return append([]StackMember{{Registration: b.Stack, Key: b.SSHKey, YAML: b.StackYAML}}, b.Group...)
}
func (b Bundle) ownsStack(name string) bool {
	for _, m := range b.members() {
		if m.Registration.Name == name {
			return true
		}
	}
	return false
}
func (b Bundle) deviceKey(stack, name string) string {
	if len(b.Group) == 0 {
		return deviceChunkName(stack, name)
	}
	sum := sha256.Sum256([]byte(stack + "\x00" + name))
	return fmt.Sprintf("device-%x", sum)
}
func (s Service) claimStacks(ctx context.Context, names []string) (func() error, error) {
	sorted := slices.Clone(names)
	slices.Sort(sorted)
	var releases []func() error
	release := func() error {
		var result error
		for i := len(releases) - 1; i >= 0; i-- {
			result = errors.Join(result, releases[i]())
		}
		releases = nil
		return result
	}
	for _, name := range sorted {
		r, err := s.Store.ClaimStackOperation(ctx, name)
		if err != nil {
			return nil, errors.Join(err, release())
		}
		releases = append(releases, r)
	}
	return release, nil
}
func (s Service) loadGroup(ctx context.Context, b *Bundle, names []string) error {
	for _, name := range names {
		if err := s.Store.CheckStackActive(ctx, name); err != nil {
			return err
		}
		reg, err := s.Store.StackRegistration(ctx, name)
		if err != nil {
			return err
		}
		member := StackMember{Registration: reg}
		if reg.SSHKeyID != "" {
			key, err := s.Store.Key(ctx, reg.SSHKeyID)
			if err != nil {
				return err
			}
			member.Key = &SnapshotKey{ID: key.ID, Seed: key.Seed}
		}
		if name == names[0] {
			b.Stack, b.SSHKey = reg, member.Key
		} else {
			b.Group = append(b.Group, member)
		}
	}
	if len(b.Group) > 0 {
		b.Version = groupVersion
	}
	return nil
}
func (b Bundle) validateGroup(check func(File) error) error {
	if len(b.Group) > 7 || len(b.Group) > 0 && b.Version != groupVersion && b.Version != mediaVersion || b.Version == groupVersion && len(b.Group) == 0 {
		return failure("bundle checkpoint group is invalid", nil)
	}
	seen := map[string]bool{}
	for i, m := range b.members() {
		name := m.Registration.Name
		if !validName(name) || seen[name] {
			return failure("bundle checkpoint group stack is invalid", fmt.Errorf("stack %q", name))
		}
		seen[name] = true
		if i == 0 {
			continue
		}
		if m.YAML == nil || m.YAML.Path != filepath.Join("stacks", name+".yaml") {
			return failure("bundle group stack YAML path is invalid", fmt.Errorf("stack %s", name))
		}
		if m.Registration.SourceDigest != "sha256:"+m.YAML.SHA256 {
			return failure("bundle group stack YAML checksum does not match", fmt.Errorf("stack %s", name))
		}
		if err := check(*m.YAML); err != nil {
			return failure("bundle group stack YAML cannot be verified", err)
		}
	}
	return nil
}
func (s Service) captureManifests(ctx context.Context, b *Bundle, staging string) error {
	for i, m := range b.members() {
		name := "stack.yaml"
		if i > 0 {
			name = filepath.Join("stacks", m.Registration.Name+".yaml")
		}
		if err := os.MkdirAll(filepath.Dir(filepath.Join(staging, name)), 0700); err != nil {
			return err
		}
		if err := copyFile(ctx, m.Registration.Source, filepath.Join(staging, name)); err != nil {
			return failure("stack YAML could not be included in the bundle", err)
		}
		file, err := describeFile(ctx, staging, name)
		if err != nil {
			return err
		}
		digest := "sha256:" + file.SHA256
		if m.Registration.SourceDigest != "" && m.Registration.SourceDigest != digest {
			return failure("stack YAML differs from the deployed manifest", fmt.Errorf("stack %s: source %s", m.Registration.Name, m.Registration.Source))
		}
		if i == 0 {
			b.StackYAML = &file
			b.Stack.SourceDigest = digest
		} else {
			b.Group[i-1].YAML = &file
			b.Group[i-1].Registration.SourceDigest = digest
		}
	}
	if len(b.Group) > 0 {
		return syncDir(filepath.Join(staging, "stacks"))
	}
	return nil
}
func validateClosedNetworks(b Bundle, all []domain.Machine, owned map[string]bool) error {
	if len(b.Group) == 0 {
		return nil
	}
	for _, m := range all {
		if b.ownsStack(m.Stack) {
			continue
		}
		for _, n := range m.NICs {
			if owned[n.NetworkID] {
				return failure("checkpoint group has an outside network attachment", fmt.Errorf("machine %s, network %s", m.Name, n.NetworkName))
			}
		}
	}
	return nil
}

// prepareGroupDefault reuses only an empty, compatible destination default
// network. Attachment IDs and saved PCI layout remain unchanged when its host
// network ID differs; those identities deliberately do not depend on network ID.
func (s Service) prepareGroupDefault(ctx context.Context, b *Bundle) error {
	if len(b.Group) == 0 {
		return nil
	}
	var networks []domain.Network
	for _, n := range b.Networks {
		if n.Stack != "" {
			networks = append(networks, n)
			continue
		}
		if n.Name != "default" {
			return failure("bundle group contains an unowned network", fmt.Errorf("network %s", n.Name))
		}
		existing, err := s.Store.ResolveNetwork(ctx, n.Name)
		if errors.Is(err, identifier.ErrNotFound) {
			networks = append(networks, n)
			continue
		}
		if err != nil {
			return err
		}
		if existing.Stack != "" || existing.MTU != n.MTU || existing.Options != n.Options {
			return failure("restore default network is incompatible", nil)
		}
		all, err := s.Store.List(ctx)
		if err != nil {
			return err
		}
		for _, m := range all {
			for _, nic := range m.NICs {
				if nic.NetworkID == existing.ID {
					return failure("restore default network is already attached", fmt.Errorf("machine %s", m.Name))
				}
			}
		}
		links, err := s.Store.ListNetworkLinks(ctx)
		if err != nil {
			return err
		}
		for _, link := range links {
			if link.NetworkID == existing.ID {
				return failure("restore default network is linked", nil)
			}
		}
		exports, err := s.Store.ListNetworkExports(ctx)
		if err != nil {
			return err
		}
		for _, e := range exports {
			if e.NetworkID == existing.ID {
				return failure("restore default network is exported", nil)
			}
		}
		pairs, err := s.Store.ListNetworkPairs(ctx)
		if err != nil {
			return err
		}
		for _, p := range pairs {
			if p.LocalNetworkID == existing.ID {
				return failure("restore default network is paired", nil)
			}
		}
		for name, m := range b.Machines {
			for i := range m.Spec.NICs {
				if m.Spec.NICs[i].NetworkID == n.ID {
					m.Spec.NICs[i].NetworkID = existing.ID
				}
			}
			b.Machines[name] = m
		}
	}
	b.Networks = networks
	return nil
}
func (s Service) registerGroup(ctx context.Context, b *Bundle, directory string, persist bool, unregistered map[string]bool, names []string) error {
	return s.registerGroupWithManifests(ctx, b, directory, persist, unregistered, names, nil)
}

func (s Service) registerGroupWithManifests(ctx context.Context, b *Bundle, directory string, persist bool, unregistered map[string]bool, names []string, manifests map[string][]byte) error {
	for i, m := range b.members() {
		reg := m.Registration
		if m.YAML != nil {
			reg.Source = filepath.Join(directory, m.YAML.Path)
			if persist {
				dir, err := os.MkdirTemp(s.Store.Dir(), "stack-manifest-")
				if err != nil {
					return err
				}
				unregistered[dir] = true
				target := filepath.Join(dir, "stack.yaml")
				if data, ok := manifests[reg.Name]; ok {
					if err := writeRestoredManifest(target, data); err != nil {
						return err
					}
					reg.SourceDigest = fmt.Sprintf("sha256:%x", sha256.Sum256(data))
				} else if err := copyFile(ctx, reg.Source, target); err != nil {
					return err
				}
				if err := syncDir(dir); err != nil {
					return err
				}
				if err := syncDir(s.Store.Dir()); err != nil {
					return err
				}
				reg.Source = target
			}
		} else {
			reg.Source, reg.SourceDigest = "", ""
		}
		if len(reg.MachineOrder) == 0 {
			for _, name := range names {
				if b.Machines[name].Spec.Stack == reg.Name {
					reg.MachineOrder = append(reg.MachineOrder, name)
				}
			}
			slices.Sort(reg.MachineOrder)
		}
		if m.Key != nil {
			if err := s.Store.PutKey(ctx, identity.Key{ID: m.Key.ID, Seed: m.Key.Seed}); err != nil {
				return err
			}
		}
		if err := s.Store.UpsertStackRegistration(ctx, reg); err != nil {
			return err
		}
		if persist && m.YAML != nil {
			delete(unregistered, filepath.Dir(reg.Source))
		}
		if i == 0 {
			b.Stack = reg
		} else {
			b.Group[i-1].Registration = reg
		}
	}
	return nil
}
