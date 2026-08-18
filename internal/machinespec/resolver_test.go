package machinespec

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/awrenn/vm/internal/domain"
)

func TestResolveAppliesImageProfileAndExplicitPrecedence(t *testing.T) {
	imageReady := &domain.ProbeSpec{Provider: "ssh", Timeout: domain.ProbeDuration(time.Second), Command: []string{"ready"}}
	overrideReady := &domain.ProbeSpec{Provider: "http", Port: 8080, SuccessStatuses: []int{200}}
	input := Input{
		ID: "machine-id", Name: "node", Stack: "demo", Source: SourceStack, VsockCID: 42,
		Image: &domain.Image{
			ID: "image-id", Tag: "demo/base", Hash: "sha256:image", Arch: "x86_64",
			CPUs: 2, MemoryMiB: 1024, BootOnceNetwork: true, SSHUser: "image-user",
			Probes: &domain.ProbeRegistration{Version: 1, Readiness: imageReady},
		},
		ImageSource: SourceStack,
		Profile: &ProfileDefaults{
			Name: "suite/node", Protocol: 1, DefinitionDigest: "sha256:profile",
			Arch: "aarch64", MachineType: "virt", CPUModel: "host", CPUs: 4, MemoryMiB: 2048,
			NICModel: "virtio-net-pci", Firmware: "/firmware", AllowEgress: true,
			NICs:        []ProfileNIC{{Role: "service"}},
			Environment: map[string]string{"ROLE": "profile", "SHARED": "profile"},
		},
		ProfileSource: SourceStack,
		NICs:          []domain.MachineNIC{{NetworkID: "network-id", NetworkName: "service", MAC: "02:00:00:00:00:01"}},
		Publications:  []domain.PortPublication{{ListenAddress: "127.0.0.1", HostPort: 8080, GuestPort: 80, Protocol: "tcp"}},
		Overrides: Overrides{
			Arch: "x86_64", CPUs: 8, MemoryMiB: 4096, AllowEgress: true, Source: SourceStack,
			Environment:   map[string]string{"SHARED": "stack-secret", "TOKEN": "guest-secret"},
			ProbeOverride: &domain.ProbeOverride{Version: 1, Readiness: overrideReady},
		},
	}
	resolved, err := Resolve(input)
	if err != nil {
		t.Fatal(err)
	}
	if resolved.Image != (ImageIdentity{ID: "image-id", Tag: "demo/base", Hash: "sha256:image"}) ||
		resolved.Profile != (ProfileIdentity{Name: "suite/node", Protocol: 1, DefinitionDigest: "sha256:profile"}) {
		t.Fatalf("identities = image %#v, profile %#v", resolved.Image, resolved.Profile)
	}
	if resolved.Arch != "x86_64" || resolved.CPUs != 8 || resolved.MemoryMiB != 4096 ||
		resolved.MachineType != "virt" || resolved.CPUModel != "host" || resolved.NICModel != "virtio-net-pci" || resolved.Firmware != "/firmware" {
		t.Fatalf("hardware = %#v", resolved)
	}
	if !resolved.AllowEgress || !resolved.BootOnceNetwork || resolved.SSHUser != "image-user" || resolved.VsockCID != 42 {
		t.Fatalf("runtime defaults = %#v", resolved)
	}
	if resolved.Environment["ROLE"] != "profile" || resolved.Environment["SHARED"] != "stack-secret" || resolved.Environment["TOKEN"] != "guest-secret" {
		t.Fatalf("environment = %#v", resolved.Environment)
	}
	if resolved.Probes == nil || resolved.Probes.Readiness == nil || resolved.Probes.Readiness.Provider != "http" {
		t.Fatalf("probes = %#v", resolved.Probes)
	}
	wantSources := map[Field]Source{
		FieldImage: SourceStack, FieldProfile: SourceStack, FieldArch: SourceStack,
		FieldCPUs: SourceStack, FieldMemory: SourceStack, FieldMachineType: SourceProfile,
		FieldAllowEgress: SourceStack, FieldProbes: SourceStack,
	}
	for field, want := range wantSources {
		if got := resolved.Provenance.Fields[field]; got != want {
			t.Fatalf("source for %q = %q, want %q", field, got, want)
		}
	}
	if resolved.Provenance.Environment["ROLE"] != SourceProfile || resolved.Provenance.Environment["SHARED"] != SourceStack {
		t.Fatalf("environment sources = %#v", resolved.Provenance.Environment)
	}
	provenance := fmt.Sprintf("%#v", resolved.Provenance)
	if strings.Contains(provenance, "stack-secret") || strings.Contains(provenance, "guest-secret") {
		t.Fatalf("provenance retained environment values: %s", provenance)
	}
}

func TestResolveRetainsImageResourcesWhenProfileLeavesThemUnset(t *testing.T) {
	resolved, err := Resolve(Input{
		ID: "machine-id", Name: "node", Source: SourceCommand,
		Image:   &domain.Image{ID: "image-id", Tag: "base", Arch: "x86_64", CPUs: 2, MemoryMiB: 1024},
		Profile: &ProfileDefaults{Name: "profile", Arch: "x86_64"},
		NICs:    []domain.MachineNIC{{NetworkName: "default"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if resolved.CPUs != 2 || resolved.MemoryMiB != 1024 || resolved.Provenance.Fields[FieldCPUs] != SourceImage || resolved.Provenance.Fields[FieldMemory] != SourceImage {
		t.Fatalf("resolved resources/sources = %d/%d %#v", resolved.CPUs, resolved.MemoryMiB, resolved.Provenance.Fields)
	}
}

func TestResolveReportsCurrentCrossFieldDiagnostics(t *testing.T) {
	tests := []struct {
		name  string
		input Input
		want  string
		cause error
	}{
		{
			name:  "resources",
			input: Input{ID: "id", Name: "node", Image: &domain.Image{Tag: "base", CPUs: 0, MemoryMiB: 512}, NICs: []domain.MachineNIC{{NetworkName: "default"}}},
			want:  "machine resources are invalid\n  machine: node\n  resolved CPUs: 0\n  resolved memory: 512 MiB\n  expected: CPUs and memory greater than zero",
			cause: ErrInvalidResources,
		},
		{
			name:  "publishing without egress",
			input: Input{ID: "id", Name: "node", Image: &domain.Image{Tag: "base", CPUs: 1, MemoryMiB: 512}, NICs: []domain.MachineNIC{{NetworkName: "default"}}, Publications: []domain.PortPublication{{HostPort: 8080}}},
			want:  "port publishing requires an egress NIC\n  machine: node\n  hint: add '--allow-egress' when creating or running the machine",
		},
		{
			name:  "profile NIC count",
			input: Input{ID: "id", Name: "node", Image: &domain.Image{Tag: "base", CPUs: 1, MemoryMiB: 512}, Profile: &ProfileDefaults{Name: "suite/node", Arch: "x86_64", NICs: []ProfileNIC{{Role: "service"}, {Role: "admin", Optional: true}}}},
			want:  "network attachments do not satisfy the profile\n  profile: suite/node\n  required NIC count: 1\n  maximum NIC count: 2\n  received NIC count: 0\n  NIC roles: service, admin (optional)\n  hint: provide networks in profile NIC role order; omit only trailing optional roles",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := Resolve(test.input)
			if err == nil || err.Error() != test.want {
				t.Fatalf("Resolve error = %q, want %q", err, test.want)
			}
			if test.cause != nil && !errors.Is(err, test.cause) {
				t.Fatalf("Resolve error = %v, want cause %v", err, test.cause)
			}
		})
	}
}

func TestValidateProfileNICsAllowsOnlyTrailingOptionalRoles(t *testing.T) {
	profile := &ProfileDefaults{Name: "suite/router", NICs: []ProfileNIC{
		{Role: "host-facing"},
		{Role: "fabric"},
		{Role: "admin", Optional: true},
	}}
	for _, count := range []int{2, 3} {
		if err := ValidateProfileNICs("router", profile, count); err != nil {
			t.Fatalf("NIC count %d rejected: %v", count, err)
		}
	}
	for _, count := range []int{0, 1, 4} {
		if err := ValidateProfileNICs("router", profile, count); err == nil {
			t.Fatalf("NIC count %d accepted", count)
		}
	}
}

func TestResolveCopiesMutableInputs(t *testing.T) {
	probe := &domain.ProbeSpec{Provider: "ssh", Command: []string{"true"}, SuccessStatuses: []int{200}}
	input := Input{
		ID: "id", Name: "node",
		Image:   &domain.Image{Tag: "base", CPUs: 1, MemoryMiB: 512, Probes: &domain.ProbeRegistration{Version: 1, Readiness: probe}},
		Profile: &ProfileDefaults{Name: "profile", Arch: "x86_64", Environment: map[string]string{"ROLE": "worker"}},
		NICs:    []domain.MachineNIC{{NetworkName: "default", MAC: "02:00:00:00:00:01"}},
		Overrides: Overrides{
			Environment: map[string]string{"TOKEN": "override"},
		},
	}
	resolved, err := Resolve(input)
	if err != nil {
		t.Fatal(err)
	}
	resolved.NICs[0].MAC = "changed"
	resolved.Environment["ROLE"] = "changed"
	resolved.Environment["TOKEN"] = "changed"
	resolved.ImageProbes.Readiness.Command[0] = "changed"
	if input.NICs[0].MAC == "changed" || input.Profile.Environment["ROLE"] == "changed" ||
		input.Overrides.Environment["TOKEN"] == "changed" || input.Image.Probes.Readiness.Command[0] == "changed" {
		t.Fatal("resolved specification aliases mutable input")
	}
	if reflect.DeepEqual(resolved.NICs, input.NICs) {
		t.Fatal("mutation did not exercise copied NIC storage")
	}
}
