// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"maps"
	"strings"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/guestenv"
	"github.com/nvidia-dev/vmctl/internal/machinespec"
)

// ResolveManagedSSHPublicKey returns the public half of the state-owned SSH
// identity used by vm shell and image builds.
type ResolveManagedSSHPublicKey func(context.Context) (string, error)

func managedSSHPublicKey(ctx context.Context, resolve ResolveManagedSSHPublicKey) (string, bool, error) {
	if resolve == nil {
		return "", false, nil
	}
	key, err := resolve(ctx)
	if err != nil {
		return "", false, err
	}
	key = strings.TrimSpace(key)
	if !strings.HasPrefix(key, "ssh-ed25519 ") {
		return "", false, &diagnostic.Error{
			Code: diagnostic.CodeCorrupt, Summary: "managed SSH identity has an invalid public key",
			Fields: []diagnostic.Field{{Label: "expected format", Value: "an Ed25519 SSH public key"}},
			Hint:   "restore the managed identity or remove both identity files to generate a new key pair",
		}
	}
	return key, true, nil
}

func applyManagedSSHPublicKey(spec *machinespec.ResolvedMachineSpec, key string) error {
	environment := maps.Clone(spec.Environment)
	if environment == nil {
		environment = make(map[string]string)
	}
	environment[guestenv.SSHAuthorizedKeyEnvironment] = key
	resolved, err := machinespec.ResolveEnvironment(environment)
	if err != nil {
		return err
	}
	spec.Environment = resolved
	if spec.Provenance.Environment == nil {
		spec.Provenance.Environment = make(map[string]machinespec.Source)
	}
	spec.Provenance.Environment[guestenv.SSHAuthorizedKeyEnvironment] = machinespec.SourcePlatform
	return nil
}
