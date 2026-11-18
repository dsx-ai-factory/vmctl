// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package stackbundle

import (
	"github.com/NVIDIA/vmctl/internal/diagnostic"
	"github.com/NVIDIA/vmctl/internal/guestenv"
	"github.com/NVIDIA/vmctl/internal/identity"
)

// SnapshotKey carries the stack identity. Insecure snapshots store it in plaintext.
// Its ID is derived from the public key and is portable between catalogs.
type SnapshotKey struct {
	ID   string `json:"id"`
	Seed []byte `json:"seed"`
}

func keyProtectionRequired() error {
	return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "stack SSH keys require a protected snapshot", Hint: "use a password-protected snapshot"}
}

func (b Bundle) validateSSHKey() error {
	for _, member := range b.members() {
		if member.Key == nil {
			if member.Registration.SSHKeyID != "" {
				return failure("snapshot is missing its stack SSH key", nil)
			}
			continue
		}
		if b.Version < 3 {
			return failure("snapshot SSH keys require format 3", nil)
		}
		if member.Key.ID != member.Registration.SSHKeyID {
			return failure("snapshot SSH key does not match its stack", nil)
		}
		key := identity.Key{ID: member.Key.ID, Seed: member.Key.Seed}
		public, err := key.PublicKey()
		if err != nil {
			return err
		}
		for _, machine := range b.Machines {
			if machine.Spec.Stack != member.Registration.Name {
				continue
			}
			if err := identity.SamePublicKey(machine.Spec.Env[guestenv.SSHAuthorizedKeyEnvironment], public); err != nil {
				return failure("snapshot machine does not authorize its stack SSH key", nil)
			}
		}
	}
	return nil
}
