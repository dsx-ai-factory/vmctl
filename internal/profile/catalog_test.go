package profile

import (
	"context"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"

	"github.com/awrenn/vm/internal/diagnostic"
	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/identifier"
	profileapi "github.com/awrenn/vm/pkg/profile"
)

type catalogTestResolver struct {
	definitions []profileapi.Definition
	resolveErr  error
	listErr     error
}

func (r *catalogTestResolver) Resolve(ctx context.Context, name string) (profileapi.Definition, error) {
	if err := ctx.Err(); err != nil {
		return profileapi.Definition{}, err
	}
	if r.resolveErr != nil {
		return profileapi.Definition{}, r.resolveErr
	}
	for _, definition := range r.definitions {
		if definition.Name == name {
			return definition, nil
		}
	}
	return profileapi.Definition{}, ErrNotFound
}

func (*catalogTestResolver) Builtins() []profileapi.Definition { return nil }

func (r *catalogTestResolver) List(ctx context.Context) ([]profileapi.Definition, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return append([]profileapi.Definition(nil), r.definitions...), r.listErr
}

func (*catalogTestResolver) WriteBuildContext(context.Context, string, io.Writer) error { return nil }

type catalogImageResolver struct {
	images map[string]domain.Image
	errors map[string]error
}

func (r catalogImageResolver) ResolveImage(name string) (domain.Image, error) {
	if err := r.errors[name]; err != nil {
		return domain.Image{}, err
	}
	image, ok := r.images[name]
	if !ok {
		return domain.Image{}, identifier.ErrNotFound
	}
	return image, nil
}

func TestCatalogServiceClassifiesProfileImages(t *testing.T) {
	builtDefinition := testCatalogDefinition("test/built", "profiles/built")
	staleDefinition := testCatalogDefinition("test/stale", "profiles/stale")
	resolver := &catalogTestResolver{definitions: []profileapi.Definition{
		{Name: "legacy", Description: "legacy profile"},
		testCatalogDefinition("test/missing", "profiles/missing"),
		builtDefinition,
		staleDefinition,
	}}
	images := catalogImageResolver{images: map[string]domain.Image{
		"profiles/built": matchingCatalogImage(builtDefinition, 2),
		"profiles/stale": {Tag: "profiles/stale", Version: 3, ProfileSuite: "test", ProfileName: "stale", ProfileDefinitionDigest: "sha256:old"},
	}}
	entries, err := NewCatalogService(resolver, images).List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 4 {
		t.Fatalf("catalog entries = %#v", entries)
	}
	wantStatuses := []CatalogStatus{CatalogLegacy, CatalogMissing, CatalogBuilt, CatalogStale}
	for index, want := range wantStatuses {
		if entries[index].Status != want {
			t.Fatalf("entry %d status = %q, want %q", index, entries[index].Status, want)
		}
	}
	if entries[0].Image != nil || entries[1].Image != nil || entries[2].Image == nil || entries[2].Image.Version != 2 || entries[3].Image == nil || entries[3].Image.Version != 3 {
		t.Fatalf("catalog images = %#v", entries)
	}
}

func TestCatalogServiceResolvesProfileDefaultAndExplicitOverride(t *testing.T) {
	definition := testCatalogDefinition("test/node", "profiles/node")
	profileImage := matchingCatalogImage(definition, 1)
	explicitImage := domain.Image{Tag: "custom/node", Arch: definition.Arch, Version: 4}
	service := NewCatalogService(&catalogTestResolver{definitions: []profileapi.Definition{definition}}, catalogImageResolver{images: map[string]domain.Image{
		definition.Image.Name: profileImage,
		explicitImage.Tag:     explicitImage,
	}})

	resolved, err := service.Resolve(context.Background(), ResolutionRequest{Profile: definition.Name, ImageRequired: true})
	if err != nil {
		t.Fatal(err)
	}
	if resolved.Definition == nil || !reflect.DeepEqual(*resolved.Definition, definition) || resolved.Image == nil || !reflect.DeepEqual(*resolved.Image, profileImage) {
		t.Fatalf("profile resolution = %#v", resolved)
	}
	resolved, err = service.Resolve(context.Background(), ResolutionRequest{Profile: definition.Name, Image: explicitImage.Tag, ImageRequired: true})
	if err != nil {
		t.Fatal(err)
	}
	if resolved.Image == nil || !reflect.DeepEqual(*resolved.Image, explicitImage) {
		t.Fatalf("explicit resolution = %#v", resolved)
	}
}

func TestCatalogServiceReportsMissingAndStaleProfileBuildsExactly(t *testing.T) {
	definition := testCatalogDefinition("test/node", "profiles/node")
	missing := NewCatalogService(&catalogTestResolver{definitions: []profileapi.Definition{definition}}, catalogImageResolver{})
	_, err := missing.Resolve(context.Background(), ResolutionRequest{Profile: definition.Name, ImageRequired: true})
	wantMissing := "profile image has not been built\n  profile: test/node\n  expected image: profiles/node\n  recipe digest: sha256:build\n  hint: run 'vm profile build test/node'"
	if err == nil || err.Error() != wantMissing || !diagnostic.IsCode(err, diagnostic.CodeNotFound) {
		t.Fatalf("missing Resolve() error = %q, want %q", err, wantMissing)
	}

	staleImage := matchingCatalogImage(definition, 1)
	staleImage.ProfileBuildDigest = "sha256:old"
	stale := NewCatalogService(&catalogTestResolver{definitions: []profileapi.Definition{definition}}, catalogImageResolver{images: map[string]domain.Image{definition.Image.Name: staleImage}})
	_, err = stale.Resolve(context.Background(), ResolutionRequest{Profile: definition.Name, ImageRequired: true})
	wantStale := "profile image build is stale\n  profile: test/node\n  expected image: profiles/node\n  recipe digest: sha256:build\n  hint: run 'vm profile build test/node'"
	if err == nil || err.Error() != wantStale || !diagnostic.IsCode(err, diagnostic.CodeNotFound) {
		t.Fatalf("stale Resolve() error = %q, want %q", err, wantStale)
	}
}

func TestCatalogServiceReportsArchitectureConflictExactly(t *testing.T) {
	definition := testCatalogDefinition("test/node", "profiles/node")
	image := domain.Image{Tag: "custom/node", Arch: "aarch64"}
	service := NewCatalogService(&catalogTestResolver{definitions: []profileapi.Definition{definition}}, catalogImageResolver{images: map[string]domain.Image{image.Tag: image}})
	_, err := service.Resolve(context.Background(), ResolutionRequest{Profile: definition.Name, Image: image.Tag, ImageRequired: true})
	const want = "image architecture is incompatible with the profile\n  profile: test/node\n  profile architecture: x86_64\n  image: custom/node\n  image architecture: aarch64\n  hint: select a compatible image or correct the profile defaults"
	if err == nil || err.Error() != want || !diagnostic.IsCode(err, diagnostic.CodeConflict) {
		t.Fatalf("Resolve() error = %q, want %q", err, want)
	}
}

func TestCatalogServiceClassifiesResolverFailureAndCancellation(t *testing.T) {
	cause := errors.New("catalog unavailable")
	service := NewCatalogService(&catalogTestResolver{listErr: cause}, catalogImageResolver{})
	_, err := service.List(context.Background())
	const want = "profile suites could not be listed"
	if err == nil || err.Error() != want || !errors.Is(err, cause) || !diagnostic.IsCode(err, diagnostic.CodeUnavailable) {
		t.Fatalf("List() error = %q, want %q", err, want)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = service.List(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled List() error = %v", err)
	}
}

func TestCatalogServiceClassifiesInspectFailureExactly(t *testing.T) {
	cause := errors.New("describe unavailable")
	service := NewCatalogService(&catalogTestResolver{resolveErr: cause}, nil)
	_, err := service.Inspect(context.Background(), "test/node")
	const want = "profile could not be inspected\n  profile: test/node"
	if err == nil || err.Error() != want || !errors.Is(err, cause) || !diagnostic.IsCode(err, diagnostic.CodeUnavailable) {
		t.Fatalf("Inspect() error = %q, want %q", err, want)
	}
}

func testCatalogDefinition(name, image string) profileapi.Definition {
	_, local, _ := strings.Cut(name, "/")
	return profileapi.Definition{
		ProtocolVersion: 1, Suite: "test", LocalName: local, Name: name, Arch: "x86_64",
		Image:            profileapi.Image{Name: image, Build: "image"},
		DefinitionDigest: "sha256:definition", BuildDigest: "sha256:build",
	}
}

func matchingCatalogImage(definition profileapi.Definition, version int64) domain.Image {
	return domain.Image{
		Tag: definition.Image.Name, Arch: definition.Arch, Version: version,
		ProfileSuite: definition.Suite, ProfileName: definition.LocalName,
		ProfileProtocol: definition.ProtocolVersion, ProfileDefinitionDigest: definition.DefinitionDigest,
		ProfileBuildDigest: definition.BuildDigest,
	}
}
