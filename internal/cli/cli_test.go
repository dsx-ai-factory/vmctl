package cli

import (
	"bytes"
	"strings"
	"testing"

	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/state"
)

func TestHelp(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := New(&stdout, &stderr).Run([]string{"help"})
	if code != 0 {
		t.Fatalf("code = %d, want 0", code)
	}
	if !strings.Contains(stdout.String(), "vm manages local virtual machines") {
		t.Fatalf("help output missing synopsis: %q", stdout.String())
	}
	if stderr.Len() != 0 {
		t.Fatalf("unexpected stderr: %q", stderr.String())
	}
}

func TestMachineCatalogCommands(t *testing.T) {
	var stdout, stderr bytes.Buffer
	c := New(&stdout, &stderr)
	c.Store = state.New(t.TempDir())

	if code := c.Run([]string{"create", "--name", "node", "--image", "ubuntu", "--cpus", "4"}); code != 0 {
		t.Fatalf("create code = %d, stderr = %q", code, stderr.String())
	}
	id := strings.TrimSpace(stdout.String())
	if len(id) != 36 {
		t.Fatalf("create ID = %q", id)
	}

	stdout.Reset()
	if code := c.Run([]string{"clone", id[:8], "--name", "copy"}); code != 0 {
		t.Fatalf("clone code = %d, stderr = %q", code, stderr.String())
	}

	stdout.Reset()
	if code := c.Run([]string{"list"}); code != 0 {
		t.Fatalf("list code = %d, stderr = %q", code, stderr.String())
	}
	if output := stdout.String(); !strings.Contains(output, "node") || !strings.Contains(output, "copy") || !strings.Contains(output, "ubuntu") {
		t.Fatalf("list output missing machines: %q", output)
	}

	stdout.Reset()
	if code := c.Run([]string{"destroy", "copy"}); code != 0 {
		t.Fatalf("destroy code = %d, stderr = %q", code, stderr.String())
	}
}

func TestAmbiguousTargetListsMatches(t *testing.T) {
	var stdout, stderr bytes.Buffer
	c := New(&stdout, &stderr)
	c.Store = state.New(t.TempDir())
	for _, machine := range []domain.Machine{
		{ID: "aa000000-0000-4000-8000-000000000000", Name: "one"},
		{ID: "ab000000-0000-4000-8000-000000000000", Name: "two"},
	} {
		if err := c.Store.Add(machine); err != nil {
			t.Fatal(err)
		}
	}
	if code := c.Run([]string{"destroy", "a"}); code != 1 {
		t.Fatalf("destroy code = %d, want 1", code)
	}
	for _, want := range []string{"aa000000", "one", "ab000000", "two"} {
		if !strings.Contains(stderr.String(), want) {
			t.Fatalf("ambiguous error missing %q: %q", want, stderr.String())
		}
	}
}

func TestNetworkCatalogCommands(t *testing.T) {
	var stdout, stderr bytes.Buffer
	c := New(&stdout, &stderr)
	c.Store = state.New(t.TempDir())

	if code := c.Run([]string{"network", "create", "--mtu", "9000", "cluster"}); code != 0 {
		t.Fatalf("network create code = %d, stderr = %q", code, stderr.String())
	}
	stdout.Reset()
	if code := c.Run([]string{"network", "list"}); code != 0 {
		t.Fatalf("network list code = %d, stderr = %q", code, stderr.String())
	}
	for _, want := range []string{"default", "1500", "cluster", "9000"} {
		if !strings.Contains(stdout.String(), want) {
			t.Fatalf("network list missing %q: %q", want, stdout.String())
		}
	}
}

func TestUnknownCommand(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := New(&stdout, &stderr).Run([]string{"wat"})
	if code != 2 {
		t.Fatalf("code = %d, want 2", code)
	}
	if !strings.Contains(stderr.String(), `unknown command "wat"`) {
		t.Fatalf("stderr missing error: %q", stderr.String())
	}
}
