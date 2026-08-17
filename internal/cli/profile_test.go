package cli

import (
	"archive/tar"
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"

	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/state"
	profileapi "github.com/awrenn/vm/pkg/profile"
)

type staticProfileResolver struct {
	definition profileapi.Definition
	archive    []byte
}

func (r *staticProfileResolver) Resolve(_ context.Context, name string) (profileapi.Definition, error) {
	if name != r.definition.Name {
		return profileapi.Definition{}, io.EOF
	}
	return r.definition, nil
}

func (*staticProfileResolver) Builtins() []profileapi.Definition { return nil }

func (r *staticProfileResolver) List(context.Context) ([]profileapi.Definition, error) {
	return []profileapi.Definition{r.definition}, nil
}

func (r *staticProfileResolver) WriteBuildContext(_ context.Context, name string, output io.Writer) error {
	if name != r.definition.Name {
		return io.EOF
	}
	_, err := output.Write(r.archive)
	return err
}

func TestProfileBuildPublishesVersionAndRunUsesProfileImage(t *testing.T) {
	resolver := profileResolverFixture(t)
	var stdout, stderr bytes.Buffer
	c := New(&stdout, &stderr)
	c.Store = state.New(t.TempDir())
	c.Reconciler = nil
	c.Profiles = resolver
	c.Builder = fakeImageBuilder{image: domain.Image{Format: "qcow2", Arch: "x86_64", CPUs: 1, MemoryMiB: 512}}
	if code := c.Run([]string{"profile", "build", resolver.definition.Name}); code != 0 {
		t.Fatalf("profile build code = %d, stderr = %q", code, stderr.String())
	}
	image, err := c.Store.ResolveImage(resolver.definition.Image.Name)
	if err != nil {
		t.Fatal(err)
	}
	if image.Version != 1 || image.ProfileSuite != "test" || image.ProfileName != "node" || image.ProfileDefinitionDigest != resolver.definition.DefinitionDigest || image.ProfileBuildDigest != resolver.definition.BuildDigest {
		t.Fatalf("profile image = %#v", image)
	}
	stdout.Reset()
	stderr.Reset()
	if code := c.Run([]string{"profile", "build", resolver.definition.Name}); code != 0 {
		t.Fatalf("profile rebuild code = %d, stderr = %q", code, stderr.String())
	}
	image, err = c.Store.ResolveImage(resolver.definition.Image.Name)
	if err != nil || image.Version != 2 {
		t.Fatalf("rebuilt profile image = %#v, %v", image, err)
	}
	stdout.Reset()
	stderr.Reset()
	c.Disk = fakeDiskCloner{path: "/machines/node/disk.qcow2"}
	backend := &fakeVMBackend{}
	c.Backend, c.Network = backend, nil
	if code := c.Run([]string{"run", "--name", "node", "--profile", resolver.definition.Name}); code != 0 {
		t.Fatalf("profile run code = %d, stderr = %q", code, stderr.String())
	}
	machine, err := c.Store.Resolve("node")
	if err != nil {
		t.Fatal(err)
	}
	if !backend.started || machine.Image != resolver.definition.Image.Name || machine.BackingImageHash != image.Hash || machine.Profile != resolver.definition.Name || machine.ProfileDefinitionDigest != resolver.definition.DefinitionDigest || machine.CPUs != 4 || machine.MemoryMiB != 3072 || machine.Env["ROLE"] != "worker" || machine.ConfigDrivePath == "" {
		t.Fatalf("profile machine = %#v, backend started = %v", machine, backend.started)
	}
	stdout.Reset()
	stderr.Reset()
	if code := c.Run([]string{"create", "--name", "staged", "--profile", resolver.definition.Name}); code != 0 {
		t.Fatalf("profile create code = %d, stderr = %q", code, stderr.String())
	}
	staged, err := c.Store.Resolve("staged")
	if err != nil || staged.Image != resolver.definition.Image.Name || staged.BackingImageHash != image.Hash || staged.Env["ROLE"] != "worker" || staged.ConfigDrivePath == "" {
		t.Fatalf("created profile machine = %#v, err = %v", staged, err)
	}
}

func TestProfileRunRejectsMissingAndStaleBuildBeforeBackendMutation(t *testing.T) {
	resolver := profileResolverFixture(t)
	var stdout, stderr bytes.Buffer
	c := New(&stdout, &stderr)
	c.Store = state.New(t.TempDir())
	c.Reconciler, c.Network = nil, nil
	c.Profiles = resolver
	backend := &fakeVMBackend{}
	c.Backend = backend
	if code := c.Run([]string{"run", "--name", "missing", "--profile", resolver.definition.Name}); code != 1 || !bytes.Contains(stderr.Bytes(), []byte("vm profile build test/node")) {
		t.Fatalf("missing build code/stderr = %d %q", code, stderr.String())
	}
	if backend.started {
		t.Fatal("missing profile build started backend")
	}
	c.Builder = fakeImageBuilder{image: domain.Image{Format: "qcow2", Arch: "x86_64", CPUs: 1, MemoryMiB: 512}}
	stderr.Reset()
	if code := c.Run([]string{"profile", "build", resolver.definition.Name}); code != 0 {
		t.Fatalf("profile build code = %d, stderr = %q", code, stderr.String())
	}
	resolver.definition.DefinitionDigest = "sha256:changed"
	stderr.Reset()
	if code := c.Run([]string{"run", "--name", "stale", "--profile", resolver.definition.Name}); code != 1 || !bytes.Contains(stderr.Bytes(), []byte("profile image build is stale")) {
		t.Fatalf("stale build code/stderr = %d %q", code, stderr.String())
	}
	if backend.started {
		t.Fatal("stale profile build started backend")
	}
}

func TestProfileNICCountAllowsOnlyTrailingOptionalRoles(t *testing.T) {
	definition := profileapi.Definition{NICs: []profileapi.NIC{
		{Role: "host-facing"},
		{Role: "fabric"},
		{Role: "admin", Optional: true},
	}}
	for _, count := range []int{2, 3} {
		if !profileNICCountValid(definition, count) {
			t.Fatalf("NIC count %d rejected", count)
		}
	}
	for _, count := range []int{0, 1, 4} {
		if profileNICCountValid(definition, count) {
			t.Fatalf("NIC count %d accepted", count)
		}
	}
}

func TestStackBuildAndUpUseProfileWithoutImageField(t *testing.T) {
	resolver := profileResolverFixture(t)
	directory := t.TempDir()
	configPath := filepath.Join(directory, "vm.yaml")
	if err := os.WriteFile(configPath, []byte("name: profile-stack\nvms:\n  node:\n    profile: test/node\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	c := New(&stdout, &stderr)
	c.Store = state.New(filepath.Join(directory, "state"))
	c.Reconciler, c.Network = nil, nil
	c.Profiles = resolver
	c.Builder = fakeImageBuilder{image: domain.Image{Format: "qcow2", Arch: "x86_64", CPUs: 1, MemoryMiB: 512}}
	c.Disk = fakeDiskCloner{path: "/machines/node/disk.qcow2"}
	backend := &fakeVMBackend{}
	c.Backend = backend
	if code := c.Run([]string{"stack", "validate", "-f", configPath}); code != 0 {
		t.Fatalf("stack validate code = %d, stderr = %q", code, stderr.String())
	}
	stdout.Reset()
	stderr.Reset()
	if code := c.Run([]string{"stack", "up", "-f", configPath}); code != 1 || !bytes.Contains(stderr.Bytes(), []byte("vm profile build test/node")) {
		t.Fatalf("stack up without build = %d, %q", code, stderr.String())
	}
	if machines, err := c.Store.List(); err != nil || len(machines) != 0 {
		t.Fatalf("missing build machines = %#v, %v", machines, err)
	}
	stdout.Reset()
	stderr.Reset()
	if code := c.Run([]string{"stack", "build", "-f", configPath}); code != 0 {
		t.Fatalf("stack build code = %d, stderr = %q", code, stderr.String())
	}
	stdout.Reset()
	stderr.Reset()
	if code := c.Run([]string{"stack", "up", "-f", configPath}); code != 0 {
		t.Fatalf("stack up code = %d, stderr = %q", code, stderr.String())
	}
	machine, err := c.Store.Resolve("node")
	if err != nil || !backend.started || machine.Stack != "profile-stack" || machine.Image != resolver.definition.Image.Name || machine.Env["ROLE"] != "worker" {
		t.Fatalf("stack profile machine = %#v, backend = %v, err = %v", machine, backend.started, err)
	}
}

func profileResolverFixture(t *testing.T) *staticProfileResolver {
	t.Helper()
	files := fstest.MapFS{"Image.pkr.hcl": {Data: []byte("packer {}\n")}}
	digest, err := profileapi.DigestBuildContext(files, ".")
	if err != nil {
		t.Fatal(err)
	}
	var archive bytes.Buffer
	writer := tar.NewWriter(&archive)
	data := files["Image.pkr.hcl"].Data
	if err := writer.WriteHeader(&tar.Header{Name: "Image.pkr.hcl", Typeflag: tar.TypeReg, Mode: 0o600, Size: int64(len(data))}); err != nil {
		t.Fatal(err)
	}
	if _, err := writer.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return &staticProfileResolver{definition: profileapi.Definition{
		ProtocolVersion: 1, Suite: "test", LocalName: "node", Name: "test/node",
		Description: "test node", Arch: "x86_64", CPUs: 4, MemoryMiB: 3072,
		NICModel: "virtio-net-pci", NICs: []profileapi.NIC{{Role: "service"}},
		Environment:      map[string]string{"ROLE": "worker"},
		Image:            profileapi.Image{Name: "profiles/test-node", Build: "image"},
		DefinitionDigest: "sha256:definition", BuildDigest: digest,
	}, archive: archive.Bytes()}
}
