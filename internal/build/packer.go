package build

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/awrenn/vm/internal/diagnostic"
	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/probe"
	toolpacker "github.com/awrenn/vm/internal/clients/packer"
)

const Entrypoint = toolpacker.Entrypoint

type Packer struct {
	Client toolpacker.Client
}

func NewPacker() Packer {
	return Packer{Client: toolpacker.NewLive(nil, nil)}
}

func NewPackerWithClient(client toolpacker.Client) Packer {
	return Packer{Client: client}
}

func (p Packer) Build(ctx context.Context, directory string, variables map[string]string) (domain.Image, error) {
	absDirectory, err := validateDirectory(directory)
	if err != nil {
		return domain.Image{}, err
	}
	artifact, err := p.client().Build(ctx, toolpacker.BuildRequest{Directory: absDirectory, Variables: variables})
	if err != nil {
		return domain.Image{}, packerFailure(absDirectory, err)
	}
	return imageFromArtifact(artifact)
}

func (p Packer) client() toolpacker.Client {
	if p.Client == nil {
		return toolpacker.NewLive(nil, nil)
	}
	return p.Client
}

func validateDirectory(directory string) (string, error) {
	absDirectory, err := filepath.Abs(directory)
	if err != nil {
		return "", &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "image build directory is invalid", Fields: []diagnostic.Field{{Label: "received path", Value: directory}}, Cause: err}
	}
	info, err := os.Stat(absDirectory)
	if err != nil {
		return "", &diagnostic.Error{Code: diagnostic.CodeNotFound, Summary: "image build directory was not found", Fields: []diagnostic.Field{{Label: "expected path", Value: absDirectory}}, Hint: "correct the image build path or create the directory", Cause: err}
	}
	if !info.IsDir() {
		return "", &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "expected an image build directory", Fields: []diagnostic.Field{{Label: "expected path", Value: absDirectory}, {Label: "found", Value: "regular file"}}}
	}
	entrypoint := filepath.Join(absDirectory, Entrypoint)
	info, err = os.Stat(entrypoint)
	if err != nil {
		return "", &diagnostic.Error{Code: diagnostic.CodeNotFound, Summary: "image build entrypoint was not found", Fields: []diagnostic.Field{{Label: "expected path", Value: entrypoint}}, Hint: "add 'Image.pkr.hcl' or correct the build directory", Cause: err}
	}
	if info.IsDir() {
		return "", &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "expected an image build entrypoint file", Fields: []diagnostic.Field{{Label: "expected path", Value: entrypoint}, {Label: "found", Value: "directory"}}}
	}
	return absDirectory, nil
}

func packerFailure(directory string, cause error) error {
	if errors.Is(cause, toolpacker.ErrNotInstalled) {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "image builder is not installed", Fields: []diagnostic.Field{{Label: "required executable", Value: "packer"}}, Hint: "install Packer and retry", Cause: cause}
	}
	var command *toolpacker.CommandError
	if errors.As(cause, &command) {
		summary := "image build failed"
		if command.Stage == toolpacker.StageInitialize {
			summary = "image builder initialization failed"
		}
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: summary, Fields: []diagnostic.Field{{Label: "build directory", Value: directory}, {Label: "builder", Value: "packer"}}, Cause: cause}
	}
	var manifest *toolpacker.ManifestError
	if errors.As(cause, &manifest) {
		return manifestDiagnostic(manifest)
	}
	return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "image build failed", Fields: []diagnostic.Field{{Label: "build directory", Value: directory}, {Label: "builder", Value: "packer"}}, Cause: cause}
}

func manifestDiagnostic(err *toolpacker.ManifestError) error {
	switch err.Problem {
	case toolpacker.ManifestNotFound:
		return &diagnostic.Error{Code: diagnostic.CodeNotFound, Summary: "image build manifest was not found", Fields: []diagnostic.Field{{Label: "expected path", Value: err.Path}}, Hint: "inspect the Packer build output and retry", Cause: err}
	case toolpacker.ManifestMalformedJSON:
		return &diagnostic.Error{Code: diagnostic.CodeCorrupt, Summary: "image build manifest is invalid", Fields: []diagnostic.Field{{Label: "source", Value: err.Path}, {Label: "problem", Value: "malformed JSON"}}, Cause: err}
	case toolpacker.ManifestNoBuild:
		return &diagnostic.Error{Code: diagnostic.CodeCorrupt, Summary: "image build manifest has no completed build", Fields: []diagnostic.Field{{Label: "source", Value: err.Path}}, Cause: err}
	case toolpacker.ManifestNoDisk:
		return &diagnostic.Error{Code: diagnostic.CodeCorrupt, Summary: "image build manifest does not identify a disk artifact", Fields: []diagnostic.Field{{Label: "source", Value: err.Path}}, Hint: "set custom_data vm.disk_path or include a .qcow2 or .raw artifact", Cause: err}
	case toolpacker.ManifestInvalidField:
		return &diagnostic.Error{Code: diagnostic.CodeCorrupt, Summary: "image build metadata is invalid", Fields: []diagnostic.Field{{Label: "source", Value: err.Path}, {Label: "field", Value: err.Field}, {Label: "received value", Value: err.Received}, {Label: "expected", Value: err.Expected}}, Cause: err}
	default:
		return &diagnostic.Error{Code: diagnostic.CodeCorrupt, Summary: "image build manifest is invalid", Fields: []diagnostic.Field{{Label: "source", Value: err.Path}}, Cause: err}
	}
}

func imageFromArtifact(artifact toolpacker.Artifact) (domain.Image, error) {
	image := domain.Image{
		DiskPath: artifact.DiskPath, Format: artifact.Format, Arch: artifact.Architecture,
		CPUs: artifact.CPUs, MemoryMiB: artifact.MemoryMiB,
		BootOnceNetwork: artifact.BootOnceNetwork, SSHUser: artifact.SSHUser,
	}
	if !artifact.HasProbes {
		return image, nil
	}
	if strings.TrimSpace(artifact.ProbeRegistration) == "" {
		return domain.Image{}, invalidProbeMetadata(artifact.Source, nil, "value must not be empty")
	}
	registration, err := probe.DecodeRegistration(artifact.ProbeRegistration)
	if err != nil {
		return domain.Image{}, invalidProbeMetadata(artifact.Source, err, "probe registration is invalid")
	}
	image.Probes = registration
	return image, nil
}

func invalidProbeMetadata(source string, cause error, problem string) error {
	return &diagnostic.Error{Code: diagnostic.CodeCorrupt, Summary: "image build metadata is invalid", Fields: []diagnostic.Field{{Label: "source", Value: source}, {Label: "field", Value: "vm.probes"}, {Label: "problem", Value: problem}}, Cause: cause}
}
