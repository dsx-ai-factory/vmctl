package disk

import (
	"context"
	"strings"
	"testing"

	"github.com/awrenn/vm/internal/domain"
)

func TestCloneCreatesQCOW2Overlay(t *testing.T) {
	var command string
	cloner := QEMUImg{Run: func(_ context.Context, name string, args ...string) error {
		command = name + " " + strings.Join(args, " ")
		return nil
	}}
	destination, err := cloner.Clone(context.Background(), domain.Image{Tag: "base", Format: "raw", DiskPath: "/images/base.raw"}, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"qemu-img create", "-f qcow2", "-F raw", "-b /images/base.raw", destination} {
		if !strings.Contains(command, want) {
			t.Fatalf("command missing %q: %s", want, command)
		}
	}
}

func TestCopyCreatesIndependentQCOW2(t *testing.T) {
	var command string
	cloner := QEMUImg{Run: func(_ context.Context, name string, args ...string) error {
		command = name + " " + strings.Join(args, " ")
		return nil
	}}
	destination, err := cloner.Copy(context.Background(), "/machines/source.qcow2", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if want := "qemu-img convert -O qcow2 /machines/source.qcow2 " + destination; command != want {
		t.Fatalf("command = %q, want %q", command, want)
	}
}
