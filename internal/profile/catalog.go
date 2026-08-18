package profile

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/awrenn/vm/internal/diagnostic"
	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/identifier"
	profileapi "github.com/awrenn/vm/pkg/profile"
)

type ImageResolver interface {
	ResolveImage(context.Context, string) (domain.Image, error)
}

type CatalogStatus string

const (
	CatalogLegacy  CatalogStatus = "legacy"
	CatalogMissing CatalogStatus = "missing"
	CatalogBuilt   CatalogStatus = "built"
	CatalogStale   CatalogStatus = "stale"
)

type CatalogEntry struct {
	Definition profileapi.Definition
	Image      *domain.Image
	Status     CatalogStatus
}

type ResolutionRequest struct {
	Profile       string
	Image         string
	ImageRequired bool
}

type Resolution struct {
	Definition *profileapi.Definition
	Image      *domain.Image
}

type CatalogService struct {
	Resolver Resolver
	Images   ImageResolver
	Timeout  time.Duration
}

func NewCatalogService(resolver Resolver, images ImageResolver) CatalogService {
	return CatalogService{Resolver: resolver, Images: images, Timeout: 15 * time.Second}
}

func (s CatalogService) List(ctx context.Context) ([]CatalogEntry, error) {
	if err := s.validateResolver(); err != nil {
		return nil, err
	}
	if err := s.validateImages(); err != nil {
		return nil, err
	}
	operationContext, cancel := s.operationContext(ctx)
	defer cancel()
	definitions, err := s.Resolver.List(operationContext)
	if err != nil {
		return nil, operationError("profile suites could not be listed", "", err)
	}
	entries := make([]CatalogEntry, 0, len(definitions))
	for _, definition := range definitions {
		if err := operationContext.Err(); err != nil {
			return nil, err
		}
		entry := CatalogEntry{Definition: definition, Status: CatalogLegacy}
		if definition.Image.Name == "" {
			entries = append(entries, entry)
			continue
		}
		image, resolveErr := s.Images.ResolveImage(operationContext, definition.Image.Name)
		switch {
		case errors.Is(resolveErr, identifier.ErrNotFound):
			entry.Status = CatalogMissing
		case resolveErr != nil:
			return nil, resolveErr
		default:
			imageCopy := image
			entry.Image = &imageCopy
			entry.Status = CatalogStale
			if imageMatchesDefinition(image, definition) {
				entry.Status = CatalogBuilt
			}
		}
		entries = append(entries, entry)
	}
	return entries, nil
}

func (s CatalogService) Inspect(ctx context.Context, name string) (profileapi.Definition, error) {
	if err := s.validateResolver(); err != nil {
		return profileapi.Definition{}, err
	}
	if name == "" {
		return profileapi.Definition{}, invalidCatalog("profile inspection target is empty")
	}
	operationContext, cancel := s.operationContext(ctx)
	defer cancel()
	definition, err := s.Resolver.Resolve(operationContext, name)
	if err != nil {
		return profileapi.Definition{}, operationError("profile could not be inspected", name, err)
	}
	return definition, nil
}

func (s CatalogService) Resolve(ctx context.Context, request ResolutionRequest) (Resolution, error) {
	if err := s.validateResolver(); err != nil {
		return Resolution{}, err
	}
	if err := s.validateImages(); err != nil {
		return Resolution{}, err
	}
	operationContext, cancel := s.operationContext(ctx)
	defer cancel()
	var definition *profileapi.Definition
	if request.Profile != "" {
		resolved, err := s.Resolver.Resolve(operationContext, request.Profile)
		if err != nil {
			return Resolution{}, operationError("profile could not be resolved", request.Profile, err)
		}
		definition = &resolved
	}
	imageTarget := request.Image
	profileDefault := false
	if imageTarget == "" && definition != nil && definition.Image.Name != "" {
		imageTarget = definition.Image.Name
		profileDefault = true
	}
	if imageTarget == "" {
		if request.ImageRequired {
			return Resolution{Definition: definition}, &diagnostic.Error{
				Code: diagnostic.CodeInvalidInput, Summary: "image is required",
				Fields: []diagnostic.Field{{Label: "expected", Value: "an explicit image or a profile with an embedded image"}},
			}
		}
		return Resolution{Definition: definition}, nil
	}
	if err := operationContext.Err(); err != nil {
		return Resolution{Definition: definition}, err
	}
	image, err := s.Images.ResolveImage(operationContext, imageTarget)
	if err != nil {
		if profileDefault && errors.Is(err, identifier.ErrNotFound) {
			return Resolution{Definition: definition}, imageBuildRequired(*definition, "profile image has not been built")
		}
		return Resolution{Definition: definition}, err
	}
	if profileDefault && !imageMatchesDefinition(image, *definition) {
		return Resolution{Definition: definition}, imageBuildRequired(*definition, "profile image build is stale")
	}
	if definition != nil && definition.Suite != "" && definition.Arch != "" && image.Arch != "" && definition.Arch != image.Arch {
		return Resolution{Definition: definition}, &diagnostic.Error{
			Code: diagnostic.CodeConflict, Summary: "image architecture is incompatible with the profile",
			Fields: []diagnostic.Field{
				{Label: "profile", Value: definition.Name}, {Label: "profile architecture", Value: definition.Arch},
				{Label: "image", Value: image.Tag}, {Label: "image architecture", Value: image.Arch},
			},
			Hint: "select a compatible image or correct the profile defaults",
		}
	}
	imageCopy := image
	return Resolution{Definition: definition, Image: &imageCopy}, nil
}

func (s CatalogService) validateResolver() error {
	if s.Resolver == nil {
		return invalidCatalog("profile resolver is unavailable")
	}
	return nil
}

func (s CatalogService) validateImages() error {
	if s.Images == nil {
		return invalidCatalog("image resolver is unavailable")
	}
	return nil
}

func (s CatalogService) operationContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if s.Timeout <= 0 {
		return context.WithCancel(ctx)
	}
	return context.WithTimeout(ctx, s.Timeout)
}

func imageMatchesDefinition(image domain.Image, definition profileapi.Definition) bool {
	return image.ProfileSuite == definition.Suite && image.ProfileName == definition.LocalName &&
		image.ProfileProtocol == definition.ProtocolVersion &&
		image.ProfileDefinitionDigest == definition.DefinitionDigest &&
		image.ProfileBuildDigest == definition.BuildDigest
}

func imageBuildRequired(definition profileapi.Definition, summary string) error {
	return &diagnostic.Error{
		Code: diagnostic.CodeNotFound, Summary: summary,
		Fields: []diagnostic.Field{
			{Label: "profile", Value: definition.Name}, {Label: "expected image", Value: definition.Image.Name},
			{Label: "recipe digest", Value: definition.BuildDigest},
		},
		Hint: fmt.Sprintf("run 'vm profile build %s'", definition.Name),
	}
}

func invalidCatalog(problem string) error {
	return &diagnostic.Error{
		Code: diagnostic.CodeInternal, Summary: "profile catalog service is unavailable",
		Fields: []diagnostic.Field{{Label: "problem", Value: problem}},
	}
}
