package qemu

import (
	"errors"
	"fmt"
	"os"
	"testing"
)

func TestRuntimeDirectoryRejectsUnexpectedOwner(t *testing.T) {
	path := t.TempDir()
	if err := os.Chmod(path, 0o700); err != nil {
		t.Fatal(err)
	}
	directory, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer directory.Close() //nolint:errcheck

	expectedUID := uint32(os.Geteuid() + 1)
	err = validateOwnerOnlyRuntimeDirectoryForUID(directory, path, expectedUID)
	var pathErr *PathError
	wantReason := fmt.Sprintf("directory owner is %d; expected current user %d", os.Geteuid(), expectedUID)
	if !errors.As(err, &pathErr) || pathErr.Path != path || pathErr.Reason != wantReason || !errors.Is(err, ErrUnsafeRuntimeDirectory) {
		t.Fatalf("owner validation error = %#v, want path %q and reason %q", err, path, wantReason)
	}
}
