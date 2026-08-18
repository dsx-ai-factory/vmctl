package profile

import (
	"archive/tar"
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/awrenn/vm/internal/domain"
	vmimage "github.com/awrenn/vm/internal/image"
	profileapi "github.com/awrenn/vm/pkg/profile"
)

func TestProfileBuildServiceStagesValidatedContextAndDelegatesImageBuild(t *testing.T) {
	const recipe = "packer {}\n"
	digestRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(digestRoot, "Image.pkr.hcl"), []byte(recipe), 0o600); err != nil {
		t.Fatal(err)
	}
	digest, err := profileapi.DigestBuildContext(os.DirFS(digestRoot), ".")
	if err != nil {
		t.Fatal(err)
	}
	definition := profileapi.Definition{
		ProtocolVersion: 1, Suite: "test", LocalName: "node", Name: "test/node", Arch: "x86_64",
		Image:            profileapi.Image{Name: "profiles/test-node", Build: "image"},
		DefinitionDigest: "sha256:definition", BuildDigest: digest,
	}
	resolver := &serviceTestResolver{
		definition: definition,
		archive: buildContextArchive(t,
			[]tar.Header{{Name: "Image.pkr.hcl", Typeflag: tar.TypeReg, Mode: 0o600}},
			[][]byte{[]byte(recipe)}),
	}
	var gotRequest vmimage.BuildRequest
	var stagedDirectory string
	images := imageBuildServiceFunc(func(_ context.Context, request vmimage.BuildRequest) (domain.Image, error) {
		gotRequest = request
		stagedDirectory = request.Directory
		data, readErr := os.ReadFile(filepath.Join(request.Directory, "Image.pkr.hcl"))
		if readErr != nil {
			return domain.Image{}, readErr
		}
		if string(data) != recipe {
			t.Fatalf("staged recipe = %q", data)
		}
		return domain.Image{Hash: "sha256:published"}, nil
	})
	service := NewBuildService(resolver, images, t.TempDir())

	image, err := service.Build(context.Background(), definition.Name)
	if err != nil {
		t.Fatal(err)
	}
	if image.Hash != "sha256:published" {
		t.Fatalf("image = %#v", image)
	}
	if gotRequest.Tag != definition.Image.Name || gotRequest.ExpectedArch != definition.Arch || gotRequest.Profile == nil ||
		gotRequest.Profile.DisplayName != definition.Name || gotRequest.Profile.Suite != definition.Suite ||
		gotRequest.Profile.Name != definition.LocalName || gotRequest.Profile.Protocol != definition.ProtocolVersion ||
		gotRequest.Profile.DefinitionDigest != definition.DefinitionDigest || gotRequest.Profile.BuildDigest != definition.BuildDigest {
		t.Fatalf("image build request = %#v", gotRequest)
	}
	if _, statErr := os.Stat(stagedDirectory); !os.IsNotExist(statErr) {
		t.Fatalf("profile build workspace remains: %v", statErr)
	}
}

type serviceTestResolver struct {
	definition profileapi.Definition
	archive    []byte
}

func (r *serviceTestResolver) Resolve(context.Context, string) (profileapi.Definition, error) {
	return r.definition, nil
}

func (*serviceTestResolver) Builtins() []profileapi.Definition { return nil }

func (r *serviceTestResolver) List(context.Context) ([]profileapi.Definition, error) {
	return []profileapi.Definition{r.definition}, nil
}

func (r *serviceTestResolver) WriteBuildContext(_ context.Context, _ string, output io.Writer) error {
	_, err := output.Write(r.archive)
	return err
}

type imageBuildServiceFunc func(context.Context, vmimage.BuildRequest) (domain.Image, error)

func (fn imageBuildServiceFunc) Build(ctx context.Context, request vmimage.BuildRequest) (domain.Image, error) {
	return fn(ctx, request)
}
