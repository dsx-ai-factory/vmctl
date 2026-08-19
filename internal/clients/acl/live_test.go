package acl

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
func TestLiveGrantsReadWrite(t *testing.T) {
	runner := &recordingRunner{}
	if err := (&Live{runner: runner}).GrantReadWrite(t.Context(), 1000, []string{"/dev/kvm", "/dev/vhost-vsock"}); err != nil {
		t.Fatal(err)
	}
	want := []string{"-m", "u:1000:rw", "/dev/kvm", "/dev/vhost-vsock"}
	if runner.spec.Executable != "setfacl" || !reflect.DeepEqual(runner.spec.Arguments, want) {
		t.Fatalf("spec = %#v", runner.spec)
	}
}
func TestLiveReturnsTypedError(t *testing.T) {
	cause := errors.New("denied")
	err := (&Live{runner: &recordingRunner{err: cause}}).GrantReadWrite(t.Context(), 1000, nil)
	var typed *Error
	if !errors.As(err, &typed) || typed.Operation != OperationGrantReadWrite || !errors.Is(err, cause) {
		t.Fatalf("error = %v, typed = %#v", err, typed)
	}
}
