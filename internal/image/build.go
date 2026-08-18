package image

import (
	"context"
	"path/filepath"
	"reflect"
	"strings"
	"time"

	"github.com/awrenn/vm/internal/diagnostic"
	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/mutation"
)

type BuildProfile struct {
	DisplayName      string
	Suite            string
	Name             string
	Protocol         int
	DefinitionDigest string
	BuildDigest      string
}

type BuildRequest struct {
	Tag          string
	Directory    string
	ExpectedArch string
	Profile      *BuildProfile
}

type BuildTarget struct {
	ImageID      string
	Tag          string
	Directory    string
	ExpectedArch string
	CreatedAt    time.Time
	Profile      *BuildProfile
}

type BuildPlan struct {
	valid          bool
	operation      Operation
	target         BuildTarget
	steps          []Step
	reconciliation ReconciliationPolicy
}

func (p BuildPlan) Resource() mutation.ResourceRef {
	return mutation.ResourceRef{Kind: mutation.ResourceImage, ID: "name:" + p.target.Tag}
}

func (p BuildPlan) Operation() Operation { return p.operation }

func (p BuildPlan) Target() BuildTarget {
	target := p.target
	target.Profile = cloneBuildProfile(target.Profile)
	return target
}

func (p BuildPlan) Steps() []Step { return append([]Step(nil), p.steps...) }

func (p BuildPlan) Reconciliation() ReconciliationPolicy { return p.reconciliation }

func (s ImageService) PlanBuild(ctx context.Context, request BuildRequest) (BuildPlan, error) {
	if s.Store == nil {
		return BuildPlan{}, invalidPlan("image store is unavailable")
	}
	if s.Builder == nil {
		return BuildPlan{}, invalidPlan("image builder is unavailable")
	}
	if request.Tag == "" {
		return BuildPlan{}, invalidPlan("image build tag is empty")
	}
	if request.Directory == "" {
		return BuildPlan{}, invalidPlan("image build directory is empty")
	}
	if err := s.Store.CheckImageBuild(ctx, request.Tag); err != nil {
		return BuildPlan{}, err
	}
	if s.newIdentifier == nil || s.now == nil {
		return BuildPlan{}, invalidPlan("image build identity allocation is unavailable")
	}
	id, err := s.newIdentifier()
	if err != nil {
		return BuildPlan{}, err
	}
	return BuildPlan{
		valid: true, operation: OperationBuild,
		target: BuildTarget{
			ImageID: id, Tag: request.Tag, Directory: request.Directory,
			ExpectedArch: request.ExpectedArch, CreatedAt: s.now().UTC(),
			Profile: cloneBuildProfile(request.Profile),
		},
		steps:          []Step{StepEnsureSSHIdentity, StepBuildImageArtifact, StepPublishImage},
		reconciliation: ReconciliationNone,
	}, nil
}

func (s ImageService) ApplyBuild(ctx context.Context, plan BuildPlan) (domain.Image, error) {
	if err := s.validateBuildPlan(plan); err != nil {
		return domain.Image{}, err
	}
	// Revalidate immediately before the first filesystem or builder effect. The
	// store repeats this guard transactionally when publication reaches SQLite.
	if err := s.Store.CheckImageBuild(ctx, plan.target.Tag); err != nil {
		return domain.Image{}, err
	}
	sshIdentity, err := s.ensureIdentity(filepath.Join(s.Store.Dir(), "ssh"))
	if err != nil {
		return domain.Image{}, err
	}
	image, err := s.Builder.Build(ctx, plan.target.Directory, map[string]string{
		"vm_ssh_authorized_key":   strings.TrimSpace(sshIdentity.PublicKey),
		"vm_ssh_private_key_file": sshIdentity.PrivateKeyPath,
	})
	if err != nil {
		return domain.Image{}, err
	}
	if image.Arch != "" && plan.target.ExpectedArch != "" && image.Arch != plan.target.ExpectedArch {
		profile := ""
		if plan.target.Profile != nil {
			profile = plan.target.Profile.DisplayName
		}
		return domain.Image{}, &diagnostic.Error{
			Code: diagnostic.CodeConflict, Summary: "profile image architecture does not match its defaults",
			Fields: []diagnostic.Field{{Label: "profile", Value: profile}, {Label: "profile architecture", Value: plan.target.ExpectedArch}, {Label: "image architecture", Value: image.Arch}},
			Hint:   "correct the embedded Packer manifest metadata",
		}
	}
	image.ID, image.Tag, image.CreatedAt = plan.target.ImageID, plan.target.Tag, plan.target.CreatedAt
	if profile := plan.target.Profile; profile != nil {
		image.ProfileSuite, image.ProfileName = profile.Suite, profile.Name
		image.ProfileProtocol = profile.Protocol
		image.ProfileDefinitionDigest, image.ProfileBuildDigest = profile.DefinitionDigest, profile.BuildDigest
	}
	return s.Store.PublishImage(ctx, image)
}

func (s ImageService) Build(ctx context.Context, request BuildRequest) (domain.Image, error) {
	plan, err := s.PlanBuild(ctx, request)
	if err != nil {
		return domain.Image{}, err
	}
	return s.ApplyBuild(ctx, plan)
}

func (s ImageService) validateBuildPlan(plan BuildPlan) error {
	if s.Store == nil {
		return invalidPlan("image store is unavailable")
	}
	if s.Builder == nil {
		return invalidPlan("image builder is unavailable")
	}
	if !plan.valid || plan.operation != OperationBuild || plan.target.ImageID == "" ||
		plan.target.Tag == "" || plan.target.Directory == "" || plan.target.CreatedAt.IsZero() {
		return invalidPlan("image build plan is uninitialized")
	}
	if !reflect.DeepEqual(plan.steps, []Step{StepEnsureSSHIdentity, StepBuildImageArtifact, StepPublishImage}) {
		return invalidPlan("image build effects are invalid")
	}
	if s.ensureIdentity == nil {
		return invalidPlan("managed SSH identity is unavailable")
	}
	return nil
}

func cloneBuildProfile(profile *BuildProfile) *BuildProfile {
	if profile == nil {
		return nil
	}
	copy := *profile
	return &copy
}
