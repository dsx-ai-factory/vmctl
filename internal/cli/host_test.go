package cli

import (
	"bytes"
	"context"
	"testing"

	"github.com/awrenn/vm/internal/diagnostic"
	"github.com/awrenn/vm/internal/host"
)

type fakeHostSetup struct {
	installed  bool
	buildTools bool
	setup      host.SetupOptions
	depsCalls  int
	setups     int
}

type fakeHostReadiness struct {
	report host.ReadinessReport
	err    error
}

func (f fakeHostReadiness) Inspect(context.Context) (host.ReadinessReport, error) {
	return f.report, f.err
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
	if code := c.Run(t.Context(), []string{"host", "deps", "--install", "--build-tools"}); code != 0 {
		t.Fatalf("host deps code = %d, stderr = %q", code, stderr.String())
	}
	if backend.depsCalls != 1 || !backend.installed || !backend.buildTools {
		t.Fatalf("dependency calls = %d, installed = %t, build tools = %t", backend.depsCalls, backend.installed, backend.buildTools)
	}
	if code := c.Run(t.Context(), []string{"host", "setup", "--apply", "--development", "--skip-deps", "--user-id", "1234"}); code != 0 {
		t.Fatalf("host setup code = %d, stderr = %q", code, stderr.String())
	}
	if backend.setups != 1 || !backend.setup.Apply || !backend.setup.Development || !backend.setup.SkipDeps || backend.setup.UserID != 1234 {
		t.Fatalf("setup options = %#v", backend.setup)
	}
}

func TestDoctorRendersServiceReportAndDiagnostic(t *testing.T) {
	var stdout, stderr bytes.Buffer
	c := New(&stdout, &stderr)
	c.HostReadiness = fakeHostReadiness{
		report: host.ReadinessReport{Checks: []host.Check{
			{Name: "linux", Required: true, OK: true, Detail: "host operating system is linux"},
			{Name: "packer", Detail: "packer not found on PATH"},
		}},
		err: &diagnostic.Error{
			Code: diagnostic.CodeUnavailable, Summary: "host is not ready",
			Fields: []diagnostic.Field{{Label: "required components", Value: "one or more checks shown above are missing"}},
			Hint:   "install the required components and run 'vm doctor' again",
		},
	}
	if code := c.Run(t.Context(), []string{"doctor"}); code != 1 {
		t.Fatalf("doctor code = %d", code)
	}
	wantOutput := "linux      ok       required host operating system is linux\npacker     missing  optional packer not found on PATH\n"
	if stdout.String() != wantOutput {
		t.Fatalf("doctor stdout = %q, want %q", stdout.String(), wantOutput)
	}
	wantError := "vm: host is not ready\n  required components: one or more checks shown above are missing\n  hint: install the required components and run 'vm doctor' again\n"
	if stderr.String() != wantError {
		t.Fatalf("doctor stderr = %q, want %q", stderr.String(), wantError)
	}
}

func TestDoctorDelegatesSuccessfulInspection(t *testing.T) {
	var stdout, stderr bytes.Buffer
	c := New(&stdout, &stderr)
	c.HostReadiness = fakeHostReadiness{report: host.ReadinessReport{
		Ready:  true,
		Checks: []host.Check{{Name: "linux", Required: true, OK: true, Detail: "host operating system is linux"}},
	}}
	if code := c.Run(t.Context(), []string{"doctor"}); code != 0 {
		t.Fatalf("doctor code = %d, stderr = %q", code, stderr.String())
	}
	if stdout.String() != "linux      ok       required host operating system is linux\n" || stderr.Len() != 0 {
		t.Fatalf("doctor output = %q, stderr = %q", stdout.String(), stderr.String())
	}
}
