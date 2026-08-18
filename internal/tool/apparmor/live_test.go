package apparmor

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/awrenn/vm/internal/subprocess"
)

type recordingRunner struct {
	spec subprocess.Spec
	err  error
}

func (r *recordingRunner) Run(_ context.Context, spec subprocess.Spec) error {
	r.spec = spec
	return r.err
}
func TestLiveReloadsProfile(t *testing.T) {
	runner := &recordingRunner{}
	client := &Live{runner: runner}
	if err := client.Reload(t.Context(), "/etc/apparmor.d/vm"); err != nil {
		t.Fatal(err)
	}
	want := []string{"-r", "/etc/apparmor.d/vm"}
	if runner.spec.Executable != "apparmor_parser" || !reflect.DeepEqual(runner.spec.Arguments, want) {
		t.Fatalf("spec = %#v", runner.spec)
	}
}
func TestLiveReturnsTypedError(t *testing.T) {
	cause := errors.New("denied")
	err := (&Live{runner: &recordingRunner{err: cause}}).Reload(t.Context(), "/profile")
	var typed *Error
	if !errors.As(err, &typed) || typed.Operation != OperationReload || !errors.Is(err, cause) {
		t.Fatalf("error = %v, typed = %#v", err, typed)
	}
}
