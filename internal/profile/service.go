package profile

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"

	"github.com/awrenn/vm/internal/diagnostic"
	"github.com/awrenn/vm/internal/domain"
	vmimage "github.com/awrenn/vm/internal/image"
)

type ImageBuildService interface {
	Build(context.Context, vmimage.BuildRequest) (domain.Image, error)
}

// BuildService owns profile resolution, build-context staging and validation,
// and delegation to the image lifecycle. Command adapters only supply a name
// and render the resulting image.
type BuildService struct {
	Resolver Resolver
	Images   ImageBuildService
	StateDir string
}

func NewBuildService(resolver Resolver, images ImageBuildService, stateDir string) BuildService {
	return BuildService{Resolver: resolver, Images: images, StateDir: stateDir}
}

func (s BuildService) Build(ctx context.Context, name string) (domain.Image, error) {
	if s.Resolver == nil {
		return domain.Image{}, &diagnostic.Error{Code: diagnostic.CodeInternal, Summary: "profile build service is unavailable", Fields: []diagnostic.Field{{Label: "problem", Value: "profile resolver is unavailable"}}}
	}
	if s.Images == nil {
		return domain.Image{}, &diagnostic.Error{Code: diagnostic.CodeInternal, Summary: "profile build service is unavailable", Fields: []diagnostic.Field{{Label: "problem", Value: "image build service is unavailable"}}}
	}
	definition, err := s.Resolver.Resolve(ctx, name)
	if err != nil {
		return domain.Image{}, operationError("profile could not be resolved", name, err)
	}
	if definition.Suite == "" || definition.Image.Name == "" || definition.Image.Build == "" {
		return domain.Image{}, &diagnostic.Error{
			Code: diagnostic.CodeInvalidInput, Summary: "profile does not contain an embedded image build",
			Fields: []diagnostic.Field{{Label: "profile", Value: definition.Name}},
			Hint:   "select a qualified profile supplied by an embedded suite",
		}
	}
	temporaryParent := filepath.Join(s.StateDir, "tmp")
	if err := os.MkdirAll(temporaryParent, 0o700); err != nil {
		return domain.Image{}, buildStorageError(temporaryParent, err)
	}
	temporary, err := os.MkdirTemp(temporaryParent, "profile-build-")
	if err != nil {
		return domain.Image{}, buildStorageError(temporaryParent, err)
	}
	defer os.RemoveAll(temporary)

	archivePath := filepath.Join(temporary, "context.tar")
	archive, err := os.OpenFile(archivePath, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil {
		return domain.Image{}, buildStorageError(archivePath, err)
	}
	limited := &maximumWriter{Writer: archive, Remaining: MaximumBuildContextBytes}
	streamErr := s.Resolver.WriteBuildContext(ctx, definition.Name, limited)
	if streamErr == nil {
		streamErr = archive.Sync()
	}
	if streamErr == nil {
		_, streamErr = archive.Seek(0, io.SeekStart)
	}
	if streamErr != nil {
		_ = archive.Close()
		return domain.Image{}, operationError("profile build context could not be loaded", definition.Name, streamErr)
	}
	buildDirectory := filepath.Join(temporary, "build")
	if err := ExtractBuildContext(archive, buildDirectory, definition.BuildDigest); err != nil {
		_ = archive.Close()
		return domain.Image{}, operationError("profile build context is invalid", definition.Name, err)
	}
	if err := archive.Close(); err != nil {
		return domain.Image{}, buildStorageError(archivePath, err)
	}

	return s.Images.Build(ctx, vmimage.BuildRequest{
		Tag: definition.Image.Name, Directory: buildDirectory, ExpectedArch: definition.Arch,
		Profile: &vmimage.BuildProfile{
			DisplayName: definition.Name, Suite: definition.Suite, Name: definition.LocalName,
			Protocol: definition.ProtocolVersion, DefinitionDigest: definition.DefinitionDigest,
			BuildDigest: definition.BuildDigest,
		},
	})
}

type maximumWriter struct {
	Writer    io.Writer
	Remaining int64
}

func (w *maximumWriter) Write(data []byte) (int, error) {
	if int64(len(data)) > w.Remaining {
		return 0, errors.New("profile build context exceeds the maximum size")
	}
	written, err := w.Writer.Write(data)
	w.Remaining -= int64(written)
	return written, err
}

func operationError(summary, name string, cause error) error {
	fields := []diagnostic.Field{}
	if name != "" {
		fields = append(fields, diagnostic.Field{Label: "profile", Value: name})
	}
	return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: summary, Fields: fields, Cause: cause}
}

func buildStorageError(path string, cause error) error {
	return &diagnostic.Error{
		Code: diagnostic.CodeUnavailable, Summary: "profile build workspace could not be prepared",
		Fields: []diagnostic.Field{{Label: "expected path", Value: path}}, Cause: cause,
	}
}
