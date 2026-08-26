// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ociregistry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/remote/transport"
	"github.com/google/go-containerregistry/pkg/v1/tarball"
	"github.com/google/go-containerregistry/pkg/v1/types"
	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/internal/imageartifact"
	"golang.org/x/sync/errgroup"
)

const (
	LabelArtifactHash     = "io.vm.image.hash"
	LabelArtifactSchema   = "io.vm.image.schema"
	LabelArtifactManifest = "io.vm.image.manifest"
	ArtifactSchema        = "vm.image/registry/v2"

	legacyLabelArtifactHash   = "dev.awrenn.vm.image.hash"
	legacyLabelArtifactSchema = "dev.awrenn.vm.image.schema"
	legacyArtifactSchema      = "vm.image/v1"

	maximumManifestSize = 1 << 20
	maximumConfigSize   = 1 << 20
	maximumLayerSize    = int64(17 << 40)
	parallelLayerJobs   = 4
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
	LayerDigests   []string
}

type registryManifest struct {
	Schema  string                `json:"schema"`
	TopHash string                `json:"topHash"`
	Layers  []imageartifact.Layer `json:"layers"`
}

type Service struct {
	Keychain  authn.Keychain
	Transport http.RoundTripper
}

func (s Service) Push(ctx context.Context, reference name.Reference, vmiPath, vmHash, architecture string, replace bool) (_ Metadata, returnErr error) {
	image, cleanup, err := imageFromVMI(vmiPath, vmHash, architecture)
	if err != nil {
		return Metadata{}, err
	}
	defer func() { returnErr = errors.Join(returnErr, cleanup()) }()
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

func (s Service) Pull(ctx context.Context, reference name.Reference, destination string) (_ Metadata, returnErr error) {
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
	if config.Config.Labels[LabelArtifactSchema] != ArtifactSchema {
		return s.pullLegacy(ctx, image, manifest, config, destination)
	}
	vmHash := config.Config.Labels[LabelArtifactHash]
	encodedChain := config.Config.Labels[LabelArtifactManifest]
	if vmHash == "" || encodedChain == "" {
		return Metadata{}, fmt.Errorf("OCI image config does not identify a vm image artifact")
	}
	var chain registryManifest
	decoder := json.NewDecoder(strings.NewReader(encodedChain))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&chain); err != nil {
		return Metadata{}, fmt.Errorf("decode OCI vm image manifest: %w", err)
	}
	if decoder.Decode(&struct{}{}) != io.EOF {
		return Metadata{}, fmt.Errorf("decode OCI vm image manifest: trailing JSON value")
	}
	if chain.Schema != ArtifactSchema || chain.TopHash != vmHash {
		return Metadata{}, fmt.Errorf("OCI vm image manifest does not match its config")
	}
	if err := imageartifact.ValidateLayers(chain.Layers, chain.TopHash); err != nil {
		return Metadata{}, fmt.Errorf("validate OCI vm image manifest: %w", err)
	}
	if len(manifest.Layers) != len(chain.Layers) || len(config.RootFS.DiffIDs) != len(chain.Layers) {
		return Metadata{}, fmt.Errorf("OCI manifest, config, and vm image layer counts do not match")
	}
	for _, descriptor := range manifest.Layers {
		if descriptor.MediaType != types.OCILayer || descriptor.Size < 1 || descriptor.Size > maximumLayerSize {
			return Metadata{}, fmt.Errorf("vm image layer descriptor is invalid")
		}
	}
	architecture := fromOCIArchitecture(config.Architecture)
	if architecture != chain.Layers[len(chain.Layers)-1].Hardware.Arch {
		return Metadata{}, fmt.Errorf("OCI architecture does not match the vm image manifest")
	}
	layers, err := image.Layers()
	if err != nil {
		return Metadata{}, fmt.Errorf("read vm image layers: %w", err)
	}
	if len(layers) != len(chain.Layers) {
		return Metadata{}, fmt.Errorf("read vm image layers: received %d layers; expected %d", len(layers), len(chain.Layers))
	}
	temporary, err := os.MkdirTemp(filepath.Dir(destination), ".vm-registry-pull-")
	if err != nil {
		return Metadata{}, fmt.Errorf("create temporary vm image layer storage: %w", err)
	}
	defer func() { returnErr = errors.Join(returnErr, os.RemoveAll(temporary)) }()
	archives := make([]string, len(layers))
	group, groupContext := errgroup.WithContext(ctx)
	group.SetLimit(parallelLayerJobs)
	for index := range layers {
		index := index
		archives[index] = filepath.Join(temporary, fmt.Sprintf("layer-%03d.tar.gz", index))
		group.Go(func() error {
			return downloadLayer(groupContext, layers[index], manifest.Layers[index], config.RootFS.DiffIDs[index], archives[index])
		})
	}
	if err := group.Wait(); err != nil {
		return Metadata{}, err
	}
	extractionRoot := filepath.Join(temporary, "bundle")
	chainImages := make([]domain.Image, len(chain.Layers))
	group, groupContext = errgroup.WithContext(ctx)
	group.SetLimit(parallelLayerJobs)
	for index := range chain.Layers {
		index := index
		group.Go(func() error {
			file, err := os.Open(archives[index])
			if err != nil {
				return fmt.Errorf("open downloaded vm image layer: %w", err)
			}
			decoded, readErr := imageartifact.ReadLayer(file, chain.Layers[index], extractionRoot)
			if closeErr := file.Close(); readErr == nil {
				readErr = closeErr
			} else if closeErr != nil {
				readErr = errors.Join(readErr, closeErr)
			}
			if readErr != nil {
				return fmt.Errorf("decode downloaded vm image layer %q: %w", chain.Layers[index].Hash, readErr)
			}
			chainImages[index] = decoded
			return groupContext.Err()
		})
	}
	if err := group.Wait(); err != nil {
		return Metadata{}, err
	}
	top := chainImages[len(chainImages)-1]
	top.Tag, top.Version, top.CreatedAt = "registry/import", 1, time.Unix(0, 0).UTC()
	output, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600) // #nosec G304 -- destination is the explicit caller-selected artifact output path
	if err != nil {
		return Metadata{}, fmt.Errorf("create downloaded vm image artifact: %w", err)
	}
	writeErr := imageartifact.Write(output, top, chainImages)
	if writeErr == nil {
		writeErr = output.Sync()
	}
	if closeErr := output.Close(); writeErr == nil {
		writeErr = closeErr
	} else if closeErr != nil {
		writeErr = errors.Join(writeErr, closeErr)
	}
	if writeErr != nil {
		cleanupErr := os.Remove(destination)
		if errors.Is(cleanupErr, os.ErrNotExist) {
			cleanupErr = nil
		}
		return Metadata{}, errors.Join(fmt.Errorf("assemble downloaded vm image artifact: %w", writeErr), cleanupErr)
	}
	return metadataForPulledImage(image, vmHash, architecture, manifest)
}

func (s Service) pullLegacy(ctx context.Context, image v1.Image, manifest *v1.Manifest, config *v1.ConfigFile, destination string) (Metadata, error) {
	vmHash := config.Config.Labels[legacyLabelArtifactHash]
	if config.Config.Labels[legacyLabelArtifactSchema] != legacyArtifactSchema || vmHash == "" {
		return Metadata{}, fmt.Errorf("OCI image config does not identify a vm image artifact")
	}
	if len(manifest.Layers) != 1 || manifest.Layers[0].MediaType != types.OCILayer || len(config.RootFS.DiffIDs) != 1 {
		return Metadata{}, fmt.Errorf("legacy OCI image must contain exactly one vm image layer")
	}
	if manifest.Layers[0].Size < 1 || manifest.Layers[0].Size > maximumLayerSize {
		return Metadata{}, fmt.Errorf("legacy vm image layer size is outside the supported range")
	}
	layers, err := image.Layers()
	if err != nil {
		return Metadata{}, fmt.Errorf("read legacy vm image layer: %w", err)
	}
	if len(layers) != 1 {
		return Metadata{}, fmt.Errorf("read legacy vm image layer: received %d layers; expected 1", len(layers))
	}
	if err := downloadLayer(ctx, layers[0], manifest.Layers[0], config.RootFS.DiffIDs[0], destination); err != nil {
		return Metadata{}, err
	}
	return metadataForPulledImage(image, vmHash, fromOCIArchitecture(config.Architecture), manifest)
}

func imageFromVMI(path, vmHash, architecture string) (_ v1.Image, _ func() error, returnErr error) {
	temporary, err := os.MkdirTemp(filepath.Dir(path), ".vm-registry-push-")
	if err != nil {
		return nil, func() error { return nil }, fmt.Errorf("create temporary registry layer storage: %w", err)
	}
	cleanup := func() error { return os.RemoveAll(temporary) }
	prepared := false
	defer func() {
		if !prepared {
			returnErr = errors.Join(returnErr, cleanup())
		}
	}()
	file, err := os.Open(path) // #nosec G304 -- path is the explicit caller-selected artifact input path
	if err != nil {
		return nil, cleanup, fmt.Errorf("open vm image artifact: %w", err)
	}
	bundle, readErr := imageartifact.ReadBundle(file, filepath.Join(temporary, "bundle"))
	if closeErr := file.Close(); readErr == nil {
		readErr = closeErr
	} else if closeErr != nil {
		readErr = errors.Join(readErr, closeErr)
	}
	if readErr != nil {
		return nil, cleanup, fmt.Errorf("decode vm image artifact: %w", readErr)
	}
	if bundle.Image.Hash != vmHash || bundle.Image.Arch != architecture {
		return nil, cleanup, fmt.Errorf("vm image artifact does not match requested registry metadata")
	}
	layerMetadata, err := imageartifact.DescribeLayers(bundle.Layers)
	if err != nil {
		return nil, cleanup, err
	}
	chain := registryManifest{Schema: ArtifactSchema, TopHash: vmHash, Layers: layerMetadata}
	encodedChain, err := json.Marshal(chain)
	if err != nil {
		return nil, cleanup, fmt.Errorf("encode OCI vm image manifest: %w", err)
	}
	if len(encodedChain) > maximumConfigSize/2 {
		return nil, cleanup, fmt.Errorf("OCI vm image manifest exceeds the supported size")
	}
	ociLayers := make([]v1.Layer, len(bundle.Layers))
	for index, artifact := range bundle.Layers {
		archive := filepath.Join(temporary, fmt.Sprintf("layer-%03d.tar.gz", index))
		output, err := os.OpenFile(archive, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600) // #nosec G304 -- archive is fixed beneath a newly created private temporary directory
		if err != nil {
			return nil, cleanup, fmt.Errorf("create registry image layer: %w", err)
		}
		writeErr := imageartifact.WriteLayer(output, artifact)
		if writeErr == nil {
			writeErr = output.Sync()
		}
		if closeErr := output.Close(); writeErr == nil {
			writeErr = closeErr
		} else if closeErr != nil {
			writeErr = errors.Join(writeErr, closeErr)
		}
		if writeErr != nil {
			return nil, cleanup, fmt.Errorf("prepare registry image layer %q: %w", artifact.Hash, writeErr)
		}
		ociLayers[index], err = tarball.LayerFromFile(archive, tarball.WithMediaType(types.OCILayer))
		if err != nil {
			return nil, cleanup, fmt.Errorf("open registry image layer %q: %w", artifact.Hash, err)
		}
	}
	image, err := mutate.AppendLayers(empty.Image, ociLayers...)
	if err != nil {
		return nil, cleanup, fmt.Errorf("append vm image OCI layers: %w", err)
	}
	config, err := image.ConfigFile()
	if err != nil {
		return nil, cleanup, fmt.Errorf("read base OCI config: %w", err)
	}
	config.Architecture = toOCIArchitecture(architecture)
	config.OS = "linux"
	if config.Config.Labels == nil {
		config.Config.Labels = make(map[string]string)
	}
	config.Config.Labels[LabelArtifactHash] = vmHash
	config.Config.Labels[LabelArtifactSchema] = ArtifactSchema
	config.Config.Labels[LabelArtifactManifest] = string(encodedChain)
	image, err = mutate.ConfigFile(image, config)
	if err != nil {
		return nil, cleanup, fmt.Errorf("set vm image OCI config: %w", err)
	}
	image = mutate.ConfigMediaType(image, types.OCIConfigJSON)
	prepared = true
	return mutate.MediaType(image, types.OCIManifestSchema1), cleanup, nil
}

func downloadLayer(ctx context.Context, layer v1.Layer, descriptor v1.Descriptor, diffID v1.Hash, destination string) (returnErr error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	compressed, err := layer.Compressed()
	if err != nil {
		return fmt.Errorf("open vm image layer: %w", err)
	}
	output, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600) // #nosec G304 -- destination is fixed beneath a newly created private temporary directory
	if err != nil {
		return errors.Join(fmt.Errorf("create downloaded vm image layer: %w", err), compressed.Close())
	}
	complete := false
	defer func() {
		if complete {
			return
		}
		if err := os.Remove(destination); err != nil && !errors.Is(err, os.ErrNotExist) {
			returnErr = errors.Join(returnErr, fmt.Errorf("remove incomplete downloaded vm image layer: %w", err))
		}
	}()
	written, copyErr := io.Copy(output, compressed)
	if copyErr == nil {
		copyErr = output.Sync()
	}
	if closeErr := output.Close(); copyErr == nil {
		copyErr = closeErr
	} else if closeErr != nil {
		copyErr = errors.Join(copyErr, closeErr)
	}
	if closeErr := compressed.Close(); copyErr == nil {
		copyErr = closeErr
	} else if closeErr != nil {
		copyErr = errors.Join(copyErr, closeErr)
	}
	if copyErr != nil {
		return fmt.Errorf("download vm image layer: %w", copyErr)
	}
	if written != descriptor.Size {
		return fmt.Errorf("downloaded vm image layer is %d bytes; expected %d", written, descriptor.Size)
	}
	downloaded, err := tarball.LayerFromFile(destination, tarball.WithMediaType(types.OCILayer))
	if err != nil {
		return fmt.Errorf("inspect downloaded vm image layer: %w", err)
	}
	digest, err := downloaded.Digest()
	if err != nil {
		return fmt.Errorf("calculate downloaded vm image layer digest: %w", err)
	}
	if digest != descriptor.Digest {
		return fmt.Errorf("downloaded vm image layer digest does not match its descriptor")
	}
	observedDiffID, err := downloaded.DiffID()
	if err != nil {
		return fmt.Errorf("calculate downloaded vm image layer diff ID: %w", err)
	}
	if observedDiffID != diffID {
		return fmt.Errorf("downloaded vm image layer diff ID does not match its config")
	}
	complete = true
	return nil
}

func metadataForImage(image v1.Image, vmHash, architecture string) (Metadata, error) {
	digest, err := image.Digest()
	if err != nil {
		return Metadata{}, err
	}
	manifest, err := image.Manifest()
	if err != nil {
		return Metadata{}, fmt.Errorf("read generated OCI manifest: %w", err)
	}
	if len(manifest.Layers) == 0 {
		return Metadata{}, fmt.Errorf("read generated OCI manifest: no image layers")
	}
	return metadataForManifest(vmHash, architecture, digest.String(), manifest), nil
}

func metadataForPulledImage(image v1.Image, vmHash, architecture string, manifest *v1.Manifest) (Metadata, error) {
	digest, err := image.Digest()
	if err != nil {
		return Metadata{}, fmt.Errorf("calculate pulled manifest digest: %w", err)
	}
	return metadataForManifest(vmHash, architecture, digest.String(), manifest), nil
}

func metadataForManifest(vmHash, architecture, digest string, manifest *v1.Manifest) Metadata {
	metadata := Metadata{VMHash: vmHash, Arch: architecture, ManifestDigest: digest}
	for _, layer := range manifest.Layers {
		metadata.LayerDigests = append(metadata.LayerDigests, layer.Digest.String())
	}
	if len(manifest.Layers) != 0 {
		top := manifest.Layers[len(manifest.Layers)-1]
		metadata.LayerDigest, metadata.LayerSize = top.Digest.String(), top.Size
	}
	return metadata
}

func (s Service) options(ctx context.Context) []remote.Option {
	options := []remote.Option{remote.WithContext(ctx), remote.WithAuthFromKeychain(s.Keychain), remote.WithJobs(parallelLayerJobs)}
	if s.Keychain == nil {
		options = []remote.Option{remote.WithContext(ctx), remote.WithAuth(authn.Anonymous), remote.WithJobs(parallelLayerJobs)}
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

func hasRegistryErrorCode(err error, codes ...transport.ErrorCode) bool {
	var transportError *transport.Error
	if !errors.As(err, &transportError) {
		return false
	}
	for _, registryError := range transportError.Errors {
		for _, code := range codes {
			if registryError.Code == code {
				return true
			}
		}
	}
	return false
}

func IsUnauthorized(err error) bool {
	return isStatus(err, http.StatusUnauthorized) || isStatus(err, http.StatusForbidden) ||
		hasRegistryErrorCode(err, transport.UnauthorizedErrorCode, transport.DeniedErrorCode)
}
func IsNotFound(err error) bool {
	return isStatus(err, http.StatusNotFound) ||
		hasRegistryErrorCode(err, transport.NameUnknownErrorCode, transport.ManifestUnknownErrorCode)
}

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
