package profile

import (
	"context"
	"errors"
	"testing"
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
