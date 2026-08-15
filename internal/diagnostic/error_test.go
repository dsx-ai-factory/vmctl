package diagnostic

import (
	"errors"
	"io/fs"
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
