package netd

import (
	"context"
	"errors"
	"strings"
	"testing"
)

type fakeRunner struct {
	links    map[string]bool
	commands []string
}

func (r *fakeRunner) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	command := name + " " + strings.Join(args, " ")
	r.commands = append(r.commands, command)
	if len(args) >= 5 && args[0] == "link" && args[1] == "add" {
		r.links[args[2]] = true
	}
	if len(args) >= 2 && args[0] == "tuntap" && args[1] == "add" {
		r.links[args[3]] = true
	}
	if len(args) >= 3 && args[0] == "link" && args[1] == "delete" {
		delete(r.links, args[2])
	}
	if len(args) == 4 && args[0] == "link" && args[1] == "show" {
		if !r.links[args[3]] {
			return []byte("Device does not exist"), errors.New("exit 1")
		}
	}
	return nil, nil
}

func TestPrepareAndReleaseAreNarrowAndIdempotent(t *testing.T) {
	runner := &fakeRunner{links: map[string]bool{}}
	service := Service{Runner: runner}
	for range 2 {
		if err := service.Prepare(context.Background(), "vmbabcdef", "vmtabcdef", 1000, 9000); err != nil {
			t.Fatal(err)
		}
	}
	joined := strings.Join(runner.commands, "\n")
	if strings.Count(joined, "link add vmbabcdef type bridge") != 1 || strings.Count(joined, "tuntap add dev vmtabcdef") != 1 {
		t.Fatalf("resources were not created idempotently:\n%s", joined)
	}
	if err := service.Release(context.Background(), "vmtabcdef"); err != nil {
		t.Fatal(err)
	}
	if runner.links["vmtabcdef"] {
		t.Fatal("TAP still exists after release")
	}
	if err := service.DeleteBridge(context.Background(), "vmbabcdef"); err != nil {
		t.Fatal(err)
	}
	if runner.links["vmbabcdef"] {
		t.Fatal("bridge still exists after deletion")
	}
}

func TestRejectsTargetsOutsideManagedPrefixes(t *testing.T) {
	service := Service{Runner: &fakeRunner{links: map[string]bool{}}}
	for _, test := range []struct{ bridge, tap string }{
		{"eth0", "vmtok"}, {"vmbok", "tap0"}, {"vmb;bad", "vmtok"},
	} {
		if err := service.Prepare(context.Background(), test.bridge, test.tap, 1000, 1500); err == nil {
			t.Fatalf("Prepare(%q, %q) succeeded", test.bridge, test.tap)
		}
	}
}
