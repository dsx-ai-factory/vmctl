package diagnostic

import (
	"errors"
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

type debugCause struct {
	path    string
	problem string
}

func (e debugCause) Error() string           { return "raw subprocess failure" }
func (e debugCause) DebugLogPath() string    { return e.path }
func (e debugCause) DebugLogProblem() string { return e.problem }

func TestErrorRendersDebugArtifactFromCause(t *testing.T) {
	err := &Error{Summary: "image build failed", Cause: debugCause{path: ".state/debug/failure.log"}}
	want := "image build failed\n  debug log: .state/debug/failure.log"
	if got := err.Error(); got != want {
		t.Fatalf("Error() = %q, want %q", got, want)
	}
}

func TestErrorRendersSecondaryDebugFailure(t *testing.T) {
	err := &Error{Summary: "image build failed", Cause: debugCause{problem: "debug directory permissions are not 0700"}}
	want := "image build failed\n  debug log failure: debug directory permissions are not 0700"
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
	if strings.Contains(err.Error(), primary.Error()) || strings.Contains(err.Error(), related.Error()) {
		t.Fatalf("rendered error exposes a cause: %q", err.Error())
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

func TestErrorRendersMultilineField(t *testing.T) {
	err := &Error{Summary: "machine reference is ambiguous", Fields: []Field{{
		Label: "matches", Lines: []string{"abc  alpha", "def  delta"},
	}}}
	want := "machine reference is ambiguous\n  matches:\n    abc  alpha\n    def  delta"
	if got := err.Error(); got != want {
		t.Fatalf("Error() = %q, want %q", got, want)
	}
}
