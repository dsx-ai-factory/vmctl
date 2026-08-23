// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package diagnostic

import (
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"testing"
)

func TestErrorRendersStructuredMessageWithoutCause(t *testing.T) {
	err := &Error{
		Code:    CodeNotFound,
		Summary: "stack file not found",
		Fields:  []Field{{Label: "expected path", Value: "/work/vm.yaml"}},
		Hint:    "use '-f <path>' to select a stack file",
		Cause:   fs.ErrNotExist,
	}
	want := "stack file not found\n  expected path: /work/vm.yaml\n  hint: use '-f <path>' to select a stack file"
	if got := err.Error(); got != want {
		t.Fatalf("Error() = %q, want %q", got, want)
	}
	if !errors.Is(err, fs.ErrNotExist) || !IsCode(err, CodeNotFound) {
		t.Fatalf("structured error did not preserve cause and code: %v", err)
	}
}

func TestErrorOmitsEmptyHintAndFields(t *testing.T) {
	err := &Error{
		Code:    CodeInvalidInput,
		Summary: "stack file is invalid",
		Fields: []Field{
			{Label: "source", Value: "/work/vm.yaml"},
			{Label: "location"},
			{Value: "unlabeled"},
		},
	}
	want := "stack file is invalid\n  source: /work/vm.yaml"
	if got := err.Error(); got != want {
		t.Fatalf("Error() = %q, want %q", got, want)
	}
}

func TestErrorRendersSystemCauseWhenHintIsUnavailable(t *testing.T) {
	err := &Error{Code: CodeUnavailable, Summary: "SSH readiness check could not be configured", Cause: errors.New("ssh read deadline could not be configured")}
	want := "SSH readiness check could not be configured\n  system error: ssh read deadline could not be configured"
	if got := err.Error(); got != want {
		t.Fatalf("Error() = %q, want %q", got, want)
	}
}

type debugCause struct {
	path    string
	problem string
}

func (e debugCause) Error() string           { return "raw subprocess failure" }
func (e debugCause) DebugLogPath() string    { return e.path }
func (e debugCause) DebugLogProblem() string { return e.problem }

func TestErrorRendersDebugArtifactFromCause(t *testing.T) {
	err := &Error{Summary: "image build failed", Cause: debugCause{path: ".state/debug/failure.log"}}
	want := "image build failed\n  debug log: .state/debug/failure.log\n  system error: raw subprocess failure"
	if got := err.Error(); got != want {
		t.Fatalf("Error() = %q, want %q", got, want)
	}
}

func TestErrorRendersSecondaryDebugFailure(t *testing.T) {
	err := &Error{Summary: "image build failed", Cause: debugCause{problem: "debug directory permissions are not 0700"}}
	want := "image build failed\n  debug log failure: debug directory permissions are not 0700\n  system error: raw subprocess failure"
	if got := err.Error(); got != want {
		t.Fatalf("Error() = %q, want %q", got, want)
	}
}

func TestErrorRetainsPrimaryAndRelatedCauses(t *testing.T) {
	primary := fs.ErrPermission
	related := errors.New("rollback failed")
	err := &Error{
		Code:    CodeInternal,
		Summary: "runtime and saved state may disagree",
		Cause:   primary,
		Related: []error{nil, related},
	}

	if !errors.Is(err, primary) {
		t.Fatal("primary cause is not discoverable")
	}
	if !errors.Is(err, related) {
		t.Fatal("related cause is not discoverable")
	}
	if !strings.Contains(err.Error(), "system error: "+primary.Error()) || strings.Contains(err.Error(), related.Error()) {
		t.Fatalf("rendered error does not expose only the primary cause: %q", err.Error())
	}
}

func TestWithRelatedPreservesStructuredRenderingAndAllCauses(t *testing.T) {
	primaryCause := errors.New("primary")
	cleanupCause := errors.New("cleanup")
	primary := &Error{Code: CodeUnavailable, Summary: "resource update failed", Cause: primaryCause}

	combined := WithRelated(primary, cleanupCause)
	if got, want := combined.Error(), "resource update failed\n  system error: primary"; got != want {
		t.Fatalf("Error() = %q, want %q", got, want)
	}
	if !errors.Is(combined, primaryCause) || !errors.Is(combined, cleanupCause) {
		t.Fatalf("combined error does not retain all causes: %v", combined)
	}
}

func TestWithRelatedPreservesRawPrimaryRendering(t *testing.T) {
	primary := errors.New("primary failure")
	cleanup := &Error{Code: CodeUnavailable, Summary: "cleanup failed"}
	combined := WithRelated(primary, cleanup)

	if got, want := combined.Error(), primary.Error(); got != want {
		t.Fatalf("Error() = %q, want %q", got, want)
	}
	if Primary(combined) != nil {
		t.Fatal("secondary diagnostic was mistaken for the primary failure")
	}
	if !errors.Is(combined, primary) || !errors.Is(combined, cleanup) {
		t.Fatalf("combined error does not retain all causes: %v", combined)
	}
}

func TestPrimaryFollowsFirstJoinedCause(t *testing.T) {
	primary := &Error{Code: CodeConflict, Summary: "primary failure"}
	cleanup := &Error{Code: CodeUnavailable, Summary: "cleanup failed"}
	if got := Primary(errors.Join(fmt.Errorf("wrapped: %w", primary), cleanup)); got != primary {
		t.Fatalf("Primary() = %#v, want %#v", got, primary)
	}
	if got := Primary(errors.Join(errors.New("raw primary"), cleanup)); got != nil {
		t.Fatalf("Primary() selected secondary diagnostic %#v", got)
	}
}

func TestIsPrimaryIgnoresRelatedSentinel(t *testing.T) {
	primary := errors.New("primary failure")
	combined := errors.Join(primary, fs.ErrPermission)
	if IsPrimary(combined, fs.ErrPermission) {
		t.Fatal("secondary permission error was mistaken for the primary failure")
	}
	if !IsPrimary(fmt.Errorf("inspect file: %w", fs.ErrPermission), fs.ErrPermission) {
		t.Fatal("wrapped primary permission error was not matched")
	}
	structured := &Error{Summary: "primary failure", Cause: primary, Related: []error{fs.ErrPermission}}
	if IsPrimary(structured, fs.ErrPermission) {
		t.Fatal("related structured permission error was mistaken for the primary failure")
	}
}

func TestIsCodeTraversesMultipleCauses(t *testing.T) {
	err := &Error{
		Code:    CodeInternal,
		Summary: "outer",
		Related: []error{&Error{Code: CodeTimeout, Summary: "timed out"}},
	}
	if !IsCode(err, CodeTimeout) {
		t.Fatal("related diagnostic code is not discoverable")
	}
}

func TestIsCodeTraversesJoinedErrors(t *testing.T) {
	err := errors.Join(errors.New("first"), &Error{Code: CodeTimeout, Summary: "timed out"})
	if !IsCode(err, CodeTimeout) {
		t.Fatal("joined diagnostic code is not discoverable")
	}
}

func TestErrorRendersMultilineField(t *testing.T) {
	err := &Error{Summary: "machine reference is ambiguous", Fields: []Field{{
		Label: "matches", Lines: []string{"abc  alpha", "def  delta"},
	}}}
	want := "machine reference is ambiguous\n  matches:\n    abc  alpha\n    def  delta"
	if got := err.Error(); got != want {
		t.Fatalf("Error() = %q, want %q", got, want)
	}
}
