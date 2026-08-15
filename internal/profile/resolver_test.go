package profile

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/awrenn/vm/internal/subprocess"
)

func TestResolveBuiltin(t *testing.T) {
	definition, err := NewResolver().Resolve(context.Background(), "aarch64-nic")
	if err != nil {
		t.Fatal(err)
	}
	if definition.Arch != "aarch64" || definition.NICModel != "virtio-net-pci" {
		t.Fatalf("unexpected profile: %#v", definition)
	}
}

func TestResolveExecutableProfile(t *testing.T) {
	resolver := ExecutableResolver{
		LookPath: func(name string) (string, error) {
			if name != "vm-profile-smartnic" {
				t.Fatalf("lookup = %q", name)
			}
			return "/plugins/" + name, nil
		},
		Run: func(_ context.Context, name string, args ...string) ([]byte, error) {
			return []byte(`{"name":"smartnic","arch":"aarch64","nic_model":"virtio-net-pci"}`), nil
		},
	}
	definition, err := resolver.Resolve(context.Background(), "smartnic")
	if err != nil || definition.Arch != "aarch64" {
		t.Fatalf("Resolve = %#v, %v", definition, err)
	}
}

func TestMissingProfile(t *testing.T) {
	resolver := ExecutableResolver{LookPath: func(string) (string, error) { return "", errors.New("missing") }}
	if _, err := resolver.Resolve(context.Background(), "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("error = %v", err)
	}
}

func TestExecutableProfileFailureWritesConfiguredDebugLog(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "debug")
	t.Setenv(subprocess.DebugDirectoryEnvironment, directory)
	resolver := NewResolver()
	resolver.LookPath = func(string) (string, error) { return "sh", nil }
	_, err := resolver.Resolve(context.Background(), "external")
	var failure *subprocess.Failure
	if !errors.As(err, &failure) || failure.LogPath == "" {
		t.Fatalf("profile error = %v, failure = %#v", err, failure)
	}
	data, readErr := os.ReadFile(failure.LogPath)
	if readErr != nil || !strings.Contains(string(data), "operation: hardware profile") {
		t.Fatalf("debug log = %q, %v", data, readErr)
	}
}
