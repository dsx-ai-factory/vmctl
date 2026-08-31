// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"testing"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
)

func TestManagedSSHPublicKeyRejectsCorruptIdentity(t *testing.T) {
	_, _, err := managedSSHPublicKey(t.Context(), func(context.Context) (string, error) {
		return "not-an-ssh-key", nil
	})
	if err == nil || !diagnostic.IsCode(err, diagnostic.CodeCorrupt) {
		t.Fatalf("managedSSHPublicKey() error = %v", err)
	}
}
