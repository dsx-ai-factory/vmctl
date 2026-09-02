// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package state

import (
	"errors"
	"fmt"
	"testing"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
)

type codedDatabaseError struct {
	code    int
	message string
}

func (e codedDatabaseError) Error() string { return e.message }
func (e codedDatabaseError) Code() int     { return e.code }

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

func TestStateUpdateErrorRendersUnclassifiedDatabaseCause(t *testing.T) {
	cause := errors.New("SQL logic error: no such column: missing (1)")
	err := stateUpdateError("apply transaction", cause)
	want := "saved state cannot be updated\n" +
		"  operation: apply transaction\n" +
		"  reason: database is unavailable\n" +
		"  system error: SQL logic error: no such column: missing (1)"
	if got := err.Error(); got != want {
		t.Fatalf("stateUpdateError() = %q, want %q", got, want)
	}
	if !errors.Is(err, cause) {
		t.Fatalf("stateUpdateError() = %v, want wrapped cause", err)
	}
}

func TestStateUpdateErrorIdentifiesForeignKeyFailure(t *testing.T) {
	cause := codedDatabaseError{code: 787, message: "constraint failed: FOREIGN KEY constraint failed (787)"}
	wrapped := fmt.Errorf("update machine %q: %w", "node", cause)
	err := stateUpdateError("apply transaction", wrapped)
	want := "saved state cannot be updated\n" +
		"  operation: apply transaction\n" +
		"  reason: foreign key constraint failed\n" +
		"  system error: update machine \"node\": constraint failed: FOREIGN KEY constraint failed (787)"
	if got := err.Error(); got != want {
		t.Fatalf("stateUpdateError() = %q, want %q", got, want)
	}
	if !errors.Is(err, cause) {
		t.Fatalf("stateUpdateError() = %v, want wrapped cause", err)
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
