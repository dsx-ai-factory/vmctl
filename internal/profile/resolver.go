package profile

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/awrenn/vm/internal/guestenv"
	"github.com/awrenn/vm/internal/subprocess"
	profileapi "github.com/awrenn/vm/pkg/profile"
)

var ErrNotFound = errors.New("profile not found")

var namePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)

type Resolver interface {
	Resolve(context.Context, string) (profileapi.Definition, error)
	Builtins() []profileapi.Definition
	List(context.Context) ([]profileapi.Definition, error)
	WriteBuildContext(context.Context, string, io.Writer) error
}

type ExecutableResolver struct {
	LookPath func(string) (string, error)
	Run      func(context.Context, string, ...string) ([]byte, error)
	Stream   func(context.Context, io.Writer, string, ...string) error
	Path     func() string
	ReadDir  func(string) ([]os.DirEntry, error)
}

func NewResolver() ExecutableResolver {
	return ExecutableResolver{
		LookPath: exec.LookPath,
		Run: func(ctx context.Context, name string, args ...string) ([]byte, error) {
			return subprocess.Output(ctx, subprocess.Spec{Operation: "vm profile suite", Executable: name, Arguments: args})
		},
		Stream: func(ctx context.Context, output io.Writer, name string, args ...string) error {
			return subprocess.Run(ctx, subprocess.Spec{Operation: "vm profile build context", Executable: name, Arguments: args, Stdout: output})
		},
		Path: func() string { return os.Getenv("PATH") }, ReadDir: os.ReadDir,
	}
}

func (r ExecutableResolver) Resolve(ctx context.Context, name string) (profileapi.Definition, error) {
	for _, definition := range r.Builtins() {
		if definition.Name == name {
			return definition, nil
		}
	}
	if strings.Contains(name, "/") {
		return r.resolveSuite(ctx, name)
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

func (r ExecutableResolver) resolveSuite(ctx context.Context, name string) (profileapi.Definition, error) {
	suite, local, ok := strings.Cut(name, "/")
	if !ok || strings.Contains(local, "/") || !namePattern.MatchString(suite) || !namePattern.MatchString(local) {
		return profileapi.Definition{}, fmt.Errorf("invalid qualified profile name %q", name)
	}
	executable, err := r.LookPath("vm-profile-" + suite)
	if err != nil {
		return profileapi.Definition{}, fmt.Errorf("%w: %q", ErrNotFound, name)
	}
	data, err := r.Run(ctx, executable, "describe", local)
	if err != nil {
		return profileapi.Definition{}, fmt.Errorf("run profile %q: %w", name, err)
	}
	var definition profileapi.Definition
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&definition); err != nil {
		return profileapi.Definition{}, fmt.Errorf("decode profile %q: %w", name, err)
	}
	if err := requireJSONEOF(decoder); err != nil {
		return profileapi.Definition{}, fmt.Errorf("decode profile %q: %w", name, err)
	}
	if definition.ProtocolVersion != profileapi.ProtocolVersion || definition.Name != name || definition.Suite != suite || definition.LocalName != local {
		return profileapi.Definition{}, fmt.Errorf("profile suite returned mismatched definition for %q", name)
	}
	if err := validate(definition); err != nil {
		return profileapi.Definition{}, err
	}
	return definition, nil
}

func (r ExecutableResolver) List(ctx context.Context) ([]profileapi.Definition, error) {
	definitions := append([]profileapi.Definition(nil), r.Builtins()...)
	seenSuites := make(map[string]string)
	for _, directory := range filepath.SplitList(r.Path()) {
		if directory == "" {
			directory = "."
		}
		entries, err := r.ReadDir(directory)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasPrefix(entry.Name(), "vm-profile-") {
				continue
			}
			info, err := entry.Info()
			if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 {
				continue
			}
			suite := strings.TrimPrefix(entry.Name(), "vm-profile-")
			if !namePattern.MatchString(suite) {
				continue
			}
			executable := filepath.Join(directory, entry.Name())
			if prior, exists := seenSuites[suite]; exists {
				if prior != executable {
					return nil, fmt.Errorf("profile suite %q is installed more than once", suite)
				}
				continue
			}
			seenSuites[suite] = executable
			data, err := r.Run(ctx, executable, "catalog")
			if err != nil {
				legacyData, legacyErr := r.Run(ctx, executable, "describe")
				if legacyErr != nil {
					return nil, fmt.Errorf("catalog profile suite %q: %w", suite, err)
				}
				var legacy profileapi.Definition
				if decodeErr := json.Unmarshal(legacyData, &legacy); decodeErr != nil || legacy.Name != suite {
					return nil, fmt.Errorf("decode legacy profile %q", suite)
				}
				if validateErr := validate(legacy); validateErr != nil {
					return nil, validateErr
				}
				definitions = append(definitions, legacy)
				continue
			}
			var catalog profileapi.Catalog
			decoder := json.NewDecoder(bytes.NewReader(data))
			decoder.DisallowUnknownFields()
			if err := decoder.Decode(&catalog); err != nil {
				return nil, fmt.Errorf("decode profile suite %q catalog: %w", suite, err)
			}
			if err := requireJSONEOF(decoder); err != nil {
				return nil, fmt.Errorf("decode profile suite %q catalog: %w", suite, err)
			}
			if catalog.ProtocolVersion != profileapi.ProtocolVersion || catalog.Suite != suite {
				return nil, fmt.Errorf("profile suite %q returned incompatible catalog", suite)
			}
			seenProfiles := make(map[string]struct{}, len(catalog.Profiles))
			for _, definition := range catalog.Profiles {
				if definition.ProtocolVersion != profileapi.ProtocolVersion || definition.Suite != suite ||
					!namePattern.MatchString(definition.LocalName) || definition.Name != suite+"/"+definition.LocalName {
					return nil, fmt.Errorf("profile suite %q returned an invalid catalog entry", suite)
				}
				if _, exists := seenProfiles[definition.LocalName]; exists {
					return nil, fmt.Errorf("profile suite %q repeated profile %q", suite, definition.LocalName)
				}
				seenProfiles[definition.LocalName] = struct{}{}
				if err := validate(definition); err != nil {
					return nil, err
				}
				definitions = append(definitions, definition)
			}
		}
	}
	sort.Slice(definitions, func(i, j int) bool { return definitions[i].Name < definitions[j].Name })
	return definitions, nil
}

func requireJSONEOF(decoder *json.Decoder) error {
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err == nil {
			return errors.New("multiple JSON values are not allowed")
		}
		return err
	}
	return nil
}

func (r ExecutableResolver) WriteBuildContext(ctx context.Context, name string, output io.Writer) error {
	definition, err := r.resolveSuite(ctx, name)
	if err != nil {
		return err
	}
	executable, err := r.LookPath("vm-profile-" + definition.Suite)
	if err != nil {
		return fmt.Errorf("%w: %q", ErrNotFound, name)
	}
	if r.Stream == nil {
		data, runErr := r.Run(ctx, executable, "build-context", definition.LocalName)
		if runErr != nil {
			return runErr
		}
		_, err = output.Write(data)
		return err
	}
	return r.Stream(ctx, output, executable, "build-context", definition.LocalName)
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
	if definition.Suite == "" && !namePattern.MatchString(definition.Name) {
		return fmt.Errorf("profile returned invalid name %q", definition.Name)
	}
	if definition.Arch == "" {
		return fmt.Errorf("profile %q has no architecture", definition.Name)
	}
	if definition.CPUs < 0 || definition.MemoryMiB < 0 {
		return fmt.Errorf("profile %q has invalid resource defaults", definition.Name)
	}
	seenNICs := make(map[string]struct{}, len(definition.NICs))
	optionalNIC := false
	for _, nic := range definition.NICs {
		if !namePattern.MatchString(nic.Role) {
			return fmt.Errorf("profile %q has invalid NIC role %q", definition.Name, nic.Role)
		}
		if _, exists := seenNICs[nic.Role]; exists {
			return fmt.Errorf("profile %q repeats NIC role %q", definition.Name, nic.Role)
		}
		if optionalNIC && !nic.Optional {
			return fmt.Errorf("profile %q has required NIC role %q after an optional role", definition.Name, nic.Role)
		}
		optionalNIC = optionalNIC || nic.Optional
		seenNICs[nic.Role] = struct{}{}
	}
	if err := guestenv.Validate(definition.Environment); err != nil {
		return fmt.Errorf("profile %q has invalid environment defaults: %w", definition.Name, err)
	}
	return nil
}
