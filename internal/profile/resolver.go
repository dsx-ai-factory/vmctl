package profile

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"sort"

	"github.com/awrenn/vm/internal/subprocess"
	profileapi "github.com/awrenn/vm/pkg/profile"
)

var ErrNotFound = errors.New("profile not found")

var namePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)

type Resolver interface {
	Resolve(context.Context, string) (profileapi.Definition, error)
	Builtins() []profileapi.Definition
}

type ExecutableResolver struct {
	LookPath func(string) (string, error)
	Run      func(context.Context, string, ...string) ([]byte, error)
}

func NewResolver() ExecutableResolver {
	return ExecutableResolver{
		LookPath: exec.LookPath,
		Run: func(ctx context.Context, name string, args ...string) ([]byte, error) {
			return subprocess.Output(ctx, subprocess.Spec{Operation: "hardware profile", Executable: name, Arguments: args})
		},
	}
}

func (r ExecutableResolver) Resolve(ctx context.Context, name string) (profileapi.Definition, error) {
	for _, definition := range r.Builtins() {
		if definition.Name == name {
			return definition, nil
		}
	}
	if !namePattern.MatchString(name) {
		return profileapi.Definition{}, fmt.Errorf("invalid profile name %q", name)
	}
	executable, err := r.LookPath("vm-profile-" + name)
	if err != nil {
		return profileapi.Definition{}, fmt.Errorf("%w: %q", ErrNotFound, name)
	}
	data, err := r.Run(ctx, executable, "describe")
	if err != nil {
		return profileapi.Definition{}, fmt.Errorf("run profile %q: %w", name, err)
	}
	var definition profileapi.Definition
	if err := json.Unmarshal(data, &definition); err != nil {
		return profileapi.Definition{}, fmt.Errorf("decode profile %q: %w", name, err)
	}
	if definition.Name != name {
		return profileapi.Definition{}, fmt.Errorf("profile executable returned name %q, want %q", definition.Name, name)
	}
	if err := validate(definition); err != nil {
		return profileapi.Definition{}, err
	}
	return definition, nil
}

func (ExecutableResolver) Builtins() []profileapi.Definition {
	definitions := []profileapi.Definition{
		{
			Name: "default", Description: "Direct QEMU x86_64 virtual machine",
			Arch: "x86_64", MachineType: "q35", CPUModel: "host",
			CPUs: 2, MemoryMiB: 2048, NICModel: "virtio-net-pci",
		},
		{
			Name: "aarch64-nic", Description: "Virt-machine aarch64 VM with a virtio NIC",
			Arch: "aarch64", MachineType: "virt", CPUModel: "host",
			CPUs: 4, MemoryMiB: 4096, NICModel: "virtio-net-pci",
		},
	}
	sort.Slice(definitions, func(i, j int) bool { return definitions[i].Name < definitions[j].Name })
	return definitions
}

func validate(definition profileapi.Definition) error {
	if !namePattern.MatchString(definition.Name) {
		return fmt.Errorf("profile returned invalid name %q", definition.Name)
	}
	if definition.Arch == "" {
		return fmt.Errorf("profile %q has no architecture", definition.Name)
	}
	if definition.CPUs < 0 || definition.MemoryMiB < 0 {
		return fmt.Errorf("profile %q has invalid resource defaults", definition.Name)
	}
	return nil
}
