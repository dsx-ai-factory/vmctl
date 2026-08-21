package vmd

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestFileStateRegistryPersistsSortedOwnerOnlyDirectories(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "config", "vm", "daemon-state-dirs.json")
	registry := &FileStateRegistry{Path: path}
	first := filepath.Join(root, "z-state")
	second := filepath.Join(root, "a-state")
	for _, directory := range []string{first, second, first} {
		if err := registry.Register(directory); err != nil {
			t.Fatal(err)
		}
	}
	directories, err := registry.Directories()
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{second, first}; !reflect.DeepEqual(directories, want) {
		t.Fatalf("directories = %#v, want %#v", directories, want)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("registry permissions = %o, want 600", info.Mode().Perm())
	}
}
