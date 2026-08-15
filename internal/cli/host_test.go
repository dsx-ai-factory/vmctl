package cli

import (
	"bytes"
	"context"
	"testing"

	"github.com/awrenn/vm/internal/host"
)

type fakeHostSetup struct {
	installed  bool
	buildTools bool
	setup      host.SetupOptions
	depsCalls  int
	setups     int
}

func (f *fakeHostSetup) Dependencies(_ context.Context, boolValue, buildTools bool) error {
	f.depsCalls++
	f.installed = boolValue
	f.buildTools = buildTools
	return nil
}

func (f *fakeHostSetup) Setup(_ context.Context, options host.SetupOptions) error {
	f.setups++
	f.setup = options
	return nil
}

func TestHostDepsAndSetupDispatch(t *testing.T) {
	var stdout, stderr bytes.Buffer
	backend := &fakeHostSetup{}
	c := New(&stdout, &stderr)
	c.HostSetup = backend
	c.Reconciler = nil
	if code := c.Run([]string{"host", "deps", "--install", "--build-tools"}); code != 0 {
		t.Fatalf("host deps code = %d, stderr = %q", code, stderr.String())
	}
	if backend.depsCalls != 1 || !backend.installed || !backend.buildTools {
		t.Fatalf("dependency calls = %d, installed = %t, build tools = %t", backend.depsCalls, backend.installed, backend.buildTools)
	}
	if code := c.Run([]string{"host", "setup", "--apply", "--development", "--skip-deps", "--user-id", "1234"}); code != 0 {
		t.Fatalf("host setup code = %d, stderr = %q", code, stderr.String())
	}
	if backend.setups != 1 || !backend.setup.Apply || !backend.setup.Development || !backend.setup.SkipDeps || backend.setup.UserID != 1234 {
		t.Fatalf("setup options = %#v", backend.setup)
	}
}
