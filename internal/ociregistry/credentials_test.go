package ociregistry

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCredentialStoreRoundTripAndDelete(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config", "registry-auth.json")
	store := CredentialStore{Path: path}
	want := Credential{Username: "alice", Secret: "sensitive-token"}
	if err := store.Save("registry.example.com", want); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("credential mode = %o", info.Mode().Perm())
	}
	got, ok, err := store.Load("registry.example.com")
	if err != nil || !ok || got != want {
		t.Fatalf("Load = %#v, %v, %v", got, ok, err)
	}
	removed, err := store.Delete("registry.example.com")
	if err != nil || !removed {
		t.Fatalf("Delete = %v, %v", removed, err)
	}
	if _, ok, err := store.Load("registry.example.com"); err != nil || ok {
		t.Fatalf("credential remains after delete: %v, %v", ok, err)
	}
}

func TestCredentialStoreRejectsInsecureFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "registry-auth.json")
	if err := os.WriteFile(path, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := (CredentialStore{Path: path}).Load("registry.example.com"); err == nil {
		t.Fatal("insecure credential file was accepted")
	}
}
