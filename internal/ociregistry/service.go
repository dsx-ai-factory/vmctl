package ociregistry

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/remote/transport"
	"github.com/google/go-containerregistry/pkg/v1/tarball"
	"github.com/google/go-containerregistry/pkg/v1/types"
)

const (
	LabelArtifactHash   = "dev.awrenn.vm.image.hash"
	LabelArtifactSchema = "dev.awrenn.vm.image.schema"
	ArtifactSchema      = "vm.image/v1"
	maximumManifestSize = 1 << 20
	maximumConfigSize   = 1 << 20
	maximumLayerSize    = int64(17 << 40)
)

type TagConflictError struct {
	Reference string
	Existing  string
	Wanted    string
}

func (e *TagConflictError) Error() string {
	return "remote image tag already selects different content"
}

type Metadata struct {
	VMHash         string
	Arch           string
	ManifestDigest string
	LayerDigest    string
	LayerSize      int64
}

type Service struct {
	Keychain  authn.Keychain
	Transport http.RoundTripper
}

func (s Service) Push(ctx context.Context, reference name.Reference, vmiPath, vmHash, architecture string, replace bool) (Metadata, error) {
	image, err := imageFromVMI(vmiPath, vmHash, architecture)
	if err != nil {
		return Metadata{}, err
	}
	digest, err := image.Digest()
	if err != nil {
		return Metadata{}, fmt.Errorf("calculate OCI manifest digest: %w", err)
	}
	options := s.options(ctx)
	existing, headErr := remote.Head(reference, options...)
	if headErr == nil {
		if existing.Digest == digest {
			return metadataForImage(image, vmHash, architecture)
		}
		if !replace {
			return Metadata{}, &TagConflictError{Reference: reference.Name(), Existing: existing.Digest.String(), Wanted: digest.String()}
		}
	} else if !isStatus(headErr, http.StatusNotFound) {
		return Metadata{}, fmt.Errorf("inspect remote image tag: %w", headErr)
	}
	if err := remote.Write(reference, image, options...); err != nil {
		return Metadata{}, fmt.Errorf("write remote image: %w", err)
	}
	published, err := remote.Head(reference, options...)
	if err != nil {
		return Metadata{}, fmt.Errorf("verify published remote image: %w", err)
	}
	if published.Digest != digest {
		return Metadata{}, fmt.Errorf("published manifest digest is %s; expected %s", published.Digest, digest)
	}
	return metadataForImage(image, vmHash, architecture)
}

func (s Service) Pull(ctx context.Context, reference name.Reference, destination string) (Metadata, error) {
	image, err := remote.Image(reference, s.options(ctx)...)
	if err != nil {
		return Metadata{}, fmt.Errorf("read remote image: %w", err)
	}
	mediaType, err := image.MediaType()
	if err != nil {
		return Metadata{}, fmt.Errorf("read OCI manifest media type: %w", err)
	}
	if mediaType != types.OCIManifestSchema1 && mediaType != types.DockerManifestSchema2 {
		return Metadata{}, fmt.Errorf("unsupported OCI manifest media type %q", mediaType)
	}
	rawManifest, err := image.RawManifest()
	if err != nil {
		return Metadata{}, fmt.Errorf("read OCI manifest: %w", err)
	}
	if len(rawManifest) > maximumManifestSize {
		return Metadata{}, fmt.Errorf("OCI manifest exceeds %d bytes", maximumManifestSize)
	}
	manifest, err := image.Manifest()
	if err != nil {
		return Metadata{}, fmt.Errorf("decode OCI manifest: %w", err)
	}
	if len(manifest.Layers) != 1 || manifest.Layers[0].MediaType != types.OCILayer {
		return Metadata{}, fmt.Errorf("OCI manifest must contain exactly one vm image layer")
	}
	if manifest.Layers[0].Size < 1 || manifest.Layers[0].Size > maximumLayerSize {
		return Metadata{}, fmt.Errorf("vm image layer size is outside the supported range")
	}
	rawConfig, err := image.RawConfigFile()
	if err != nil {
		return Metadata{}, fmt.Errorf("read OCI image config: %w", err)
	}
	if len(rawConfig) < 1 || len(rawConfig) > maximumConfigSize {
		return Metadata{}, fmt.Errorf("OCI image config size is outside the supported range")
	}
	config, err := image.ConfigFile()
	if err != nil {
		return Metadata{}, fmt.Errorf("read OCI image config: %w", err)
	}
	vmHash := config.Config.Labels[LabelArtifactHash]
	if config.Config.Labels[LabelArtifactSchema] != ArtifactSchema || vmHash == "" {
		return Metadata{}, fmt.Errorf("OCI image config does not identify a vm image artifact")
	}
	if len(config.RootFS.DiffIDs) != 1 {
		return Metadata{}, fmt.Errorf("OCI image config must identify exactly one layer")
	}
	layers, err := image.Layers()
	if err != nil || len(layers) != 1 {
		return Metadata{}, fmt.Errorf("read vm image layer: %w", err)
	}
	compressed, err := layers[0].Compressed()
	if err != nil {
		return Metadata{}, fmt.Errorf("open vm image layer: %w", err)
	}
	destinationFile, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		primary := fmt.Errorf("create downloaded vm image artifact: %w", err)
		return Metadata{}, errors.Join(primary, compressed.Close())
	}
	written, copyErr := io.Copy(destinationFile, compressed)
	if copyErr == nil {
		copyErr = destinationFile.Sync()
	}
	if closeErr := destinationFile.Close(); copyErr == nil {
		copyErr = closeErr
	}
	if closeErr := compressed.Close(); copyErr == nil {
		copyErr = closeErr
	}
	if copyErr != nil {
		return Metadata{}, fmt.Errorf("download vm image layer: %w", copyErr)
	}
	descriptor := manifest.Layers[0]
	if written != descriptor.Size {
		return Metadata{}, fmt.Errorf("downloaded vm image layer is %d bytes; expected %d", written, descriptor.Size)
	}
	downloaded, err := tarball.LayerFromFile(destination, tarball.WithMediaType(types.OCILayer))
	if err != nil {
		return Metadata{}, fmt.Errorf("inspect downloaded vm image layer: %w", err)
	}
	digest, err := downloaded.Digest()
	if err != nil || digest != descriptor.Digest {
		return Metadata{}, fmt.Errorf("downloaded vm image layer digest does not match its descriptor")
	}
	diffID, err := downloaded.DiffID()
	if err != nil || diffID != config.RootFS.DiffIDs[0] {
		return Metadata{}, fmt.Errorf("downloaded vm image layer diff ID does not match its config")
	}
	manifestDigest, err := image.Digest()
	if err != nil {
		return Metadata{}, fmt.Errorf("calculate pulled manifest digest: %w", err)
	}
	return Metadata{VMHash: vmHash, Arch: fromOCIArchitecture(config.Architecture), ManifestDigest: manifestDigest.String(), LayerDigest: descriptor.Digest.String(), LayerSize: descriptor.Size}, nil
}

func imageFromVMI(path, vmHash, architecture string) (v1.Image, error) {
	layer, err := tarball.LayerFromFile(path, tarball.WithMediaType(types.OCILayer))
	if err != nil {
		return nil, fmt.Errorf("open vm image artifact as OCI layer: %w", err)
	}
	image, err := mutate.AppendLayers(empty.Image, layer)
	if err != nil {
		return nil, fmt.Errorf("append vm image OCI layer: %w", err)
	}
	config, err := image.ConfigFile()
	if err != nil {
		return nil, fmt.Errorf("read base OCI config: %w", err)
	}
	config.Architecture = toOCIArchitecture(architecture)
	config.OS = "linux"
	if config.Config.Labels == nil {
		config.Config.Labels = make(map[string]string)
	}
	config.Config.Labels[LabelArtifactHash] = vmHash
	config.Config.Labels[LabelArtifactSchema] = ArtifactSchema
	image, err = mutate.ConfigFile(image, config)
	if err != nil {
		return nil, fmt.Errorf("set vm image OCI config: %w", err)
	}
	return mutate.MediaType(image, types.OCIManifestSchema1), nil
}

func metadataForImage(image v1.Image, vmHash, architecture string) (Metadata, error) {
	digest, err := image.Digest()
	if err != nil {
		return Metadata{}, err
	}
	manifest, err := image.Manifest()
	if err != nil || len(manifest.Layers) != 1 {
		return Metadata{}, fmt.Errorf("read generated OCI manifest: %w", err)
	}
	return Metadata{VMHash: vmHash, Arch: architecture, ManifestDigest: digest.String(), LayerDigest: manifest.Layers[0].Digest.String(), LayerSize: manifest.Layers[0].Size}, nil
}

func (s Service) options(ctx context.Context) []remote.Option {
	options := []remote.Option{remote.WithContext(ctx), remote.WithAuthFromKeychain(s.Keychain)}
	if s.Keychain == nil {
		options = []remote.Option{remote.WithContext(ctx), remote.WithAuth(authn.Anonymous)}
	}
	if s.Transport != nil {
		options = append(options, remote.WithTransport(s.Transport))
	}
	return options
}

func isStatus(err error, status int) bool {
	var transportError *transport.Error
	return errors.As(err, &transportError) && transportError.StatusCode == status
}

func IsUnauthorized(err error) bool {
	return isStatus(err, http.StatusUnauthorized) || isStatus(err, http.StatusForbidden)
}
func IsNotFound(err error) bool { return isStatus(err, http.StatusNotFound) }

func toOCIArchitecture(architecture string) string {
	if architecture == "x86_64" {
		return "amd64"
	}
	return architecture
}

func fromOCIArchitecture(architecture string) string {
	if architecture == "amd64" {
		return "x86_64"
	}
	return architecture
}
