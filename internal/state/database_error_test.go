// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package state

import (
	"errors"
	"testing"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
)

func TestStateReadErrorUsesTypedDecodeClassification(t *testing.T) {
	raw := errors.New("invalid connection")
	unavailable := stateReadError("list machines", raw)
	if !diagnostic.IsCode(unavailable, diagnostic.CodeUnavailable) || diagnostic.IsCode(unavailable, diagnostic.CodeCorrupt) {
		t.Fatalf("untyped error classification = %v", unavailable)
	}

	decodeCause := errors.New("bad timestamp")
	corrupt := stateReadError("list machines", stateDecodeError(decodeCause))
	if !diagnostic.IsCode(corrupt, diagnostic.CodeCorrupt) || !errors.Is(corrupt, decodeCause) {
		t.Fatalf("decode error classification = %v", corrupt)
	}
	if got, want := corrupt.Error(), "saved state is invalid\n  invalid field: database row\n  hint: restore the state database from a valid backup"; got != want {
		t.Fatalf("error = %q, want %q", got, want)
	}
}

func TestReadRollbackErrorRetainsPrimaryAndRollbackFailures(t *testing.T) {
	primary := errors.New("read failed")
	rollback := errors.New("rollback failed")
	err := readRollbackError(primary, rollback)
	if !errors.Is(err, primary) || !errors.Is(err, rollback) {
		t.Fatalf("readRollbackError() = %v, want both causes", err)
	}
	if got, want := err.Error(), primary.Error(); got != want {
		t.Fatalf("readRollbackError() = %q, want primary %q", got, want)
	}
}
