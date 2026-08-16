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

func TestResolveQualifiedSuiteProfile(t *testing.T) {
	resolver := ExecutableResolver{
		LookPath: func(name string) (string, error) {
			if name != "vm-profile-network" {
				t.Fatalf("lookup = %q", name)
			}
			return "/plugins/" + name, nil
		},
		Run: func(_ context.Context, name string, args ...string) ([]byte, error) {
			if name != "/plugins/vm-profile-network" || strings.Join(args, " ") != "describe dhcp" {
				t.Fatalf("run = %q %#v", name, args)
			}
			return []byte(`{"protocol_version":1,"suite":"network","local_name":"dhcp","name":"network/dhcp","arch":"x86_64","cpus":2,"memory_mib":1024,"image":{"name":"services/dhcp","build":"image"},"definition_digest":"sha256:def","build_digest":"sha256:build"}`), nil
		},
	}
	definition, err := resolver.Resolve(context.Background(), "network/dhcp")
	if err != nil || definition.Image.Name != "services/dhcp" {
		t.Fatalf("Resolve = %#v, %v", definition, err)
	}
}

func TestResolveQualifiedSuiteProfileRejectsTrailingJSON(t *testing.T) {
	resolver := ExecutableResolver{
		LookPath: func(string) (string, error) { return "/plugins/vm-profile-network", nil },
		Run: func(context.Context, string, ...string) ([]byte, error) {
			return []byte(`{"protocol_version":1,"suite":"network","local_name":"dhcp","name":"network/dhcp","arch":"x86_64","cpus":2,"memory_mib":1024}{}`), nil
		},
	}
	if _, err := resolver.Resolve(context.Background(), "network/dhcp"); err == nil || !strings.Contains(err.Error(), "multiple JSON values") {
		t.Fatalf("Resolve error = %v", err)
	}
}

func TestListDiscoversExecutableSuiteCatalog(t *testing.T) {
	directory := t.TempDir()
	executable := filepath.Join(directory, "vm-profile-network")
	if err := os.WriteFile(executable, nil, 0o700); err != nil {
		t.Fatal(err)
	}
	resolver := NewResolver()
	resolver.Path = func() string { return directory }
	resolver.Run = func(_ context.Context, name string, args ...string) ([]byte, error) {
		if name != executable || strings.Join(args, " ") != "catalog" {
			t.Fatalf("run = %q %#v", name, args)
		}
		return []byte(`{"protocol_version":1,"suite":"network","profiles":[{"protocol_version":1,"suite":"network","local_name":"dhcp","name":"network/dhcp","arch":"x86_64","cpus":2,"memory_mib":1024,"image":{"name":"services/dhcp","build":"image"},"definition_digest":"sha256:def","build_digest":"sha256:build"}]}`), nil
	}
	definitions, err := resolver.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(definitions) != 3 || definitions[2].Name != "network/dhcp" {
		t.Fatalf("definitions = %#v", definitions)
	}
}

func TestListRejectsDuplicateSuiteProfiles(t *testing.T) {
	directory := t.TempDir()
	executable := filepath.Join(directory, "vm-profile-network")
	if err := os.WriteFile(executable, nil, 0o700); err != nil {
		t.Fatal(err)
	}
	resolver := NewResolver()
	resolver.Path = func() string { return directory }
	resolver.Run = func(context.Context, string, ...string) ([]byte, error) {
		definition := `{"protocol_version":1,"suite":"network","local_name":"dhcp","name":"network/dhcp","arch":"x86_64","cpus":2,"memory_mib":1024}`
		return []byte(`{"protocol_version":1,"suite":"network","profiles":[` + definition + `,` + definition + `]}`), nil
	}
	if _, err := resolver.List(context.Background()); err == nil || !strings.Contains(err.Error(), "repeated profile") {
		t.Fatalf("List error = %v", err)
	}
}

func TestListRetainsLegacySingleProfileExecutable(t *testing.T) {
	directory := t.TempDir()
	executable := filepath.Join(directory, "vm-profile-smartnic")
	if err := os.WriteFile(executable, nil, 0o700); err != nil {
		t.Fatal(err)
	}
	resolver := NewResolver()
	resolver.Path = func() string { return directory }
	resolver.Run = func(_ context.Context, _ string, args ...string) ([]byte, error) {
		if len(args) == 1 && args[0] == "catalog" {
			return nil, errors.New("unsupported")
		}
		return []byte(`{"name":"smartnic","arch":"aarch64","cpus":4,"memory_mib":4096}`), nil
	}
	definitions, err := resolver.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(definitions) != 3 || definitions[2].Name != "smartnic" {
		t.Fatalf("definitions = %#v", definitions)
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
	if readErr != nil || !strings.Contains(string(data), "operation: vm profile suite") {
		t.Fatalf("debug log = %q, %v", data, readErr)
	}
}
