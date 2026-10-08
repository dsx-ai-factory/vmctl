// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package passt

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/nvidia-dev/vmctl/internal/subprocess"
)

func TestArgumentsPreserveGuestNetworkAndExplicitPublications(t *testing.T) {
	args, err := Arguments(Config{Socket: "/runtime/egress.sock", Forwards: []Forward{
		{Protocol: "tcp", ListenAddress: "127.0.0.1", HostPort: 8080, GuestPort: 80},
		{Protocol: "tcp", ListenAddress: "::1", HostPort: 8443, GuestPort: 443},
	}})
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(args, " ")
	for _, want := range []string{"--address 10.0.2.15", "--gateway 10.0.2.2", "--mtu 1500", "--dns-forward 10.0.2.3", "--tcp-ports 127.0.0.1/8080:80", "--tcp-ports ::1/8443:443", "--udp-ports none"} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing %q in %q", want, joined)
		}
	}
	if strings.Contains(joined, "--tcp-ports none") {
		t.Fatal("explicit TCP publications conflict with none")
	}
}

func TestArgumentsRejectInvalidEndpoints(t *testing.T) {
	for _, f := range []Forward{
		{Protocol: "sctp", HostPort: 80, GuestPort: 80},
		{Protocol: "tcp", HostPort: 0, GuestPort: 80},
		{Protocol: "udp", HostPort: 80, GuestPort: 65536},
		{Protocol: "tcp", ListenAddress: "0.0.0.0/1-65535", HostPort: 80, GuestPort: 80},
	} {
		if _, err := Arguments(Config{Forwards: []Forward{f}}); err == nil {
			t.Errorf("accepted %+v", f)
		}
	}
}

func TestStartUsesIndependentUserServiceAndPreservesFailure(t *testing.T) {
	cause := errors.New("service failed")
	var spec subprocess.Spec
	client := &Live{LookPath: func(string) (string, error) { return "/usr/bin/passt", nil }, Run: func(_ context.Context, s subprocess.Spec) error { spec = s; return cause }}
	err := client.Start(context.Background(), Config{Unit: "vm-passt-test.service", Socket: "/runtime/egress.sock"})
	if !errors.Is(err, cause) {
		t.Fatalf("lost failure: %v", err)
	}
	if spec.Executable != "systemd-run" {
		t.Fatalf("unexpected executable %q", spec.Executable)
	}
	for _, want := range []string{"--user", "--collect", "--property=Restart=on-failure", "--one-off", "/usr/bin/passt"} {
		found := false
		for _, arg := range spec.Arguments {
			if arg == want {
				found = true
			}
		}
		if !found {
			t.Errorf("missing %q in %v", want, spec.Arguments)
		}
	}
}

func TestStopAbsentUnitIsIdempotent(t *testing.T) {
	calls := 0
	client := &Live{Run: func(_ context.Context, s subprocess.Spec) error {
		calls++
		if !reflect.DeepEqual(s.Arguments, []string{"--user", "show", "missing.service", "--property=LoadState", "--value"}) {
			t.Fatalf("unexpected command %v", s.Arguments)
		}
		_, err := s.Stdout.Write([]byte("not-found\n"))
		return err
	}}
	if err := client.Stop(context.Background(), "missing.service"); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("got %d calls", calls)
	}
}

func TestFailureDiagnostic(t *testing.T) {
	cause := errors.New("permission denied")
	err := failure("start passt service", "vm-passt-test.service", cause)
	want := "external networking operation failed\n  operation: start passt service\n  service: vm-passt-test.service\n  hint: run 'sudo vm host setup --apply', then inspect the passt user service with 'journalctl --user'"
	if err.Error() != want {
		t.Fatalf("diagnostic = %q, want %q", err.Error(), want)
	}
	if !errors.Is(err, cause) {
		t.Fatal("cause was lost")
	}
}
