// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package image

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/nvidia-dev/vmctl/internal/action"
	"github.com/nvidia-dev/vmctl/internal/clients/qemuimg"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/internal/imageartifact"
)

type ExportRequest struct {
	Target      string
	Destination string
	Output      io.Writer
}

type ExportResult struct {
	Image    domain.Image
	Streamed bool
}

type ImportRequest struct {
	SourcePath string
	Input      io.Reader
	Tag        string
	Replace    bool
}

type ArtifactImportRequest struct {
	Source       io.Reader
	SourceLabel  string
	Tag          string
	Replace      bool
	ExpectedHash string
	ExpectedArch string
}

func (s ImageService) Export(ctx context.Context, request ExportRequest) (ExportResult, error) {
	if s.Store == nil {
		return ExportResult{}, invalidOperation("image store is unavailable")
	}
	if request.Target == "" {
		return ExportResult{}, invalidOperation("image export target is empty")
	}
	if request.Destination == "" {
		return ExportResult{}, invalidOperation("image export destination is empty")
	}
	if err := ctx.Err(); err != nil {
		return ExportResult{}, err
	}
	image, err := s.ResolveExport(ctx, request.Target)
	if err != nil {
		return ExportResult{}, err
	}
	if request.Destination == "-" {
		if request.Output == nil {
			return ExportResult{}, invalidOperation("image export stream is unavailable")
		}
		if err := s.WriteArtifact(ctx, image, request.Output); err != nil {
			return ExportResult{}, exportError(request.Target, "standard output", err)
		}
		return ExportResult{Image: image, Streamed: true}, nil
	}
	if err := writeArtifactFile(ctx, request.Destination, func(writer io.Writer) error {
		return s.WriteArtifact(ctx, image, writer)
	}); err != nil {
		return ExportResult{}, exportError(request.Target, request.Destination, err)
	}
	return ExportResult{Image: image}, nil
}

// ExportArtifact writes one verified image envelope to output. Registry
// transport composes this capability without resolving or validating images in
// a command adapter.
func (s ImageService) ExportArtifact(ctx context.Context, target string, output io.Writer) (domain.Image, error) {
	image, err := s.ResolveExport(ctx, target)
	if err != nil {
		return domain.Image{}, err
	}
	if err := s.WriteArtifact(ctx, image, output); err != nil {
		return domain.Image{}, err
	}
	return image, nil
}

func (s ImageService) ResolveExport(ctx context.Context, target string) (domain.Image, error) {
	if s.Store == nil {
		return domain.Image{}, invalidOperation("image store is unavailable")
	}
	if target == "" {
		return domain.Image{}, invalidOperation("image export target is empty")
	}
	if err := ctx.Err(); err != nil {
		return domain.Image{}, err
	}
	image, err := s.Store.ResolveImage(ctx, target)
	if err != nil {
		return domain.Image{}, err
	}
	chain, err := s.Store.ResolveImageChain(ctx, image)
	if err != nil {
		return domain.Image{}, err
	}
	for _, layer := range chain {
		if err := s.Store.VerifyImage(layer); err != nil {
			return domain.Image{}, err
		}
	}
	return image, nil
}

func (s ImageService) WriteArtifact(ctx context.Context, image domain.Image, output io.Writer) error {
	if s.Store == nil {
		return invalidOperation("image store is unavailable")
	}
	if output == nil {
		return invalidOperation("image export stream is unavailable")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	chain, err := s.Store.ResolveImageChain(ctx, image)
	if err != nil {
		return err
	}
	return imageartifact.Write(output, image, chain)
}

func (s ImageService) Import(ctx context.Context, request ImportRequest) (domain.Image, error) {
	if s.Store == nil {
		return domain.Image{}, invalidOperation("image store is unavailable")
	}
	if request.SourcePath == "" {
		return domain.Image{}, invalidOperation("image import source is empty")
	}
	if request.SourcePath == "-" {
		return s.ImportArtifact(ctx, ArtifactImportRequest{
			Source: request.Input, SourceLabel: request.SourcePath,
			Tag: request.Tag, Replace: request.Replace,
		})
	}
	source, err := os.Open(request.SourcePath)
	if err != nil {
		return domain.Image{}, importOpenError(request.SourcePath, err)
	}
	info, statErr := source.Stat()
	if statErr != nil || !info.Mode().IsRegular() {
		primary := &diagnostic.Error{
			Code: diagnostic.CodeInvalidInput, Summary: "image artifact must be a regular file",
			Fields: []diagnostic.Field{{Label: "expected path", Value: request.SourcePath}}, Cause: statErr,
		}
		return domain.Image{}, diagnostic.WithRelated(primary, source.Close())
	}
	published, importErr := s.ImportArtifact(ctx, ArtifactImportRequest{
		Source: source, SourceLabel: request.SourcePath, Tag: request.Tag, Replace: request.Replace,
	})
	closeErr := source.Close()
	if importErr != nil {
		return domain.Image{}, diagnostic.WithRelated(importErr, closeErr)
	}
	if closeErr != nil {
		return domain.Image{}, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "image artifact could not be closed", Fields: []diagnostic.Field{{Label: "source", Value: request.SourcePath}}, Cause: closeErr}
	}
	return published, nil
}

// ImportArtifact verifies and publishes an already-open image envelope. It is
// shared by local imports and registry pulls so temporary storage, identity,
// metadata checks, and catalog publication have one owner.
func (s ImageService) ImportArtifact(ctx context.Context, request ArtifactImportRequest) (_ domain.Image, returnErr error) {
	if s.Store == nil {
		return domain.Image{}, invalidOperation("image store is unavailable")
	}
	if request.Source == nil {
		return domain.Image{}, invalidOperation("image import stream is unavailable")
	}
	if err := ctx.Err(); err != nil {
		return domain.Image{}, err
	}
	if _, err := s.Store.ListImages(ctx); err != nil {
		return domain.Image{}, err
	}
	imageDirectory := filepath.Join(s.Store.Dir(), "images")
	if err := os.MkdirAll(imageDirectory, 0o700); err != nil {
		return domain.Image{}, &diagnostic.Error{
			Code: diagnostic.CodeUnavailable, Summary: "image import storage cannot be created",
			Fields: []diagnostic.Field{{Label: "expected path", Value: imageDirectory}}, Cause: err,
		}
	}
	temporary, err := os.MkdirTemp(imageDirectory, ".import-")
	if err != nil {
		return domain.Image{}, &diagnostic.Error{
			Code: diagnostic.CodeUnavailable, Summary: "temporary image import storage cannot be created",
			Fields: []diagnostic.Field{{Label: "expected path", Value: imageDirectory}}, Cause: err,
		}
	}
	defer func() {
		if cleanupErr := os.RemoveAll(temporary); cleanupErr != nil {
			cleanup := &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "temporary image import storage could not be removed", Fields: []diagnostic.Field{{Label: "expected path", Value: temporary}}, Cause: cleanupErr}
			if returnErr == nil {
				returnErr = cleanup
			} else {
				returnErr = diagnostic.WithRelated(returnErr, cleanup)
			}
		}
	}()
	bundle, err := imageartifact.ReadBundle(request.Source, temporary)
	if err != nil {
		return domain.Image{}, &diagnostic.Error{
			Code: diagnostic.CodeCorrupt, Summary: "image artifact is invalid",
			Fields: []diagnostic.Field{{Label: "source", Value: request.SourceLabel}, {Label: "problem", Value: "artifact content could not be decoded"}},
			Hint:   "obtain a complete artifact exported by a compatible vm version", Cause: err,
		}
	}
	if err := s.validateImportedLayers(ctx, bundle.Layers); err != nil {
		return domain.Image{}, importedLayerError(request.SourceLabel, err)
	}
	image, provenance := bundle.Image, bundle.Source
	if request.ExpectedHash != "" && image.Hash != request.ExpectedHash {
		return domain.Image{}, &diagnostic.Error{
			Code: diagnostic.CodeCorrupt, Summary: "remote image metadata does not match its artifact",
			Fields: []diagnostic.Field{{Label: "source", Value: request.SourceLabel}, {Label: "config hash", Value: request.ExpectedHash}, {Label: "artifact hash", Value: image.Hash}},
		}
	}
	if request.ExpectedArch != "" && image.Arch != request.ExpectedArch {
		return domain.Image{}, &diagnostic.Error{
			Code: diagnostic.CodeCorrupt, Summary: "remote image architecture does not match its artifact",
			Fields: []diagnostic.Field{{Label: "source", Value: request.SourceLabel}, {Label: "config architecture", Value: request.ExpectedArch}, {Label: "artifact architecture", Value: image.Arch}},
		}
	}
	tag := request.Tag
	if tag == "" {
		tag = provenance.Name
	}
	if s.newIdentifier == nil || s.now == nil {
		return domain.Image{}, invalidOperation("image import identity allocation is unavailable")
	}
	id, err := s.newIdentifier()
	if err != nil {
		return domain.Image{}, err
	}
	image.ID, image.Tag, image.CreatedAt = id, tag, s.now().UTC()
	if err := ctx.Err(); err != nil {
		return domain.Image{}, err
	}
	for _, layer := range bundle.Layers[:len(bundle.Layers)-1] {
		if _, err := s.Store.PublishImageArtifact(ctx, layer); err != nil {
			if diagnostic.Primary(err) != nil {
				return domain.Image{}, err
			}
			return domain.Image{}, &diagnostic.Error{
				Code: diagnostic.CodeUnavailable, Summary: "image parent layer could not be published",
				Fields: []diagnostic.Field{{Label: "source", Value: request.SourceLabel}, {Label: "layer hash", Value: layer.Hash}}, Cause: err,
			}
		}
	}
	published, err := s.Store.PublishImportedImage(ctx, image, request.Replace)
	if err != nil {
		if diagnostic.Primary(err) != nil {
			return domain.Image{}, err
		}
		return domain.Image{}, &diagnostic.Error{
			Code: diagnostic.CodeUnavailable, Summary: "image artifact could not be published",
			Fields: []diagnostic.Field{{Label: "source", Value: request.SourceLabel}, {Label: "image", Value: tag}}, Cause: err,
		}
	}
	return published, nil
}

func (s ImageService) validateImportedLayers(ctx context.Context, layers []domain.Image) error {
	if len(layers) < 2 {
		return nil
	}
	if s.Disks == nil {
		return invalidOperation("image layer inspection is unavailable")
	}
	for index, layer := range layers {
		info, err := s.Disks.Inspect(ctx, layer.DiskPath)
		if err != nil {
			return fmt.Errorf("inspect image layer %q: %w", layer.Hash, err)
		}
		if info.Format != layer.Format {
			return fmt.Errorf("image layer %q disk format is %q; expected %q", layer.Hash, info.Format, layer.Format)
		}
		if layer.VirtualSizeBytes > 0 && info.VirtualSizeBytes != layer.VirtualSizeBytes {
			return fmt.Errorf("image layer %q virtual size is %d; expected %d", layer.Hash, info.VirtualSizeBytes, layer.VirtualSizeBytes)
		}
		if index == 0 {
			if info.BackingFilename != "" {
				return fmt.Errorf("image root layer %q unexpectedly has backing file %q", layer.Hash, info.BackingFilename)
			}
			continue
		}
		parent := layers[index-1]
		canonical := filepath.Join("..", strings.TrimPrefix(parent.Hash, "sha256:"), filepath.Base(parent.DiskPath))
		if filepath.Clean(info.BackingFilename) != filepath.Clean(canonical) {
			return fmt.Errorf("image layer %q backing reference is %q; expected %q", layer.Hash, info.BackingFilename, canonical)
		}
		if filepath.Clean(info.FullBackingFilename) != filepath.Clean(parent.DiskPath) {
			return fmt.Errorf("image layer %q resolves backing file %q; expected %q", layer.Hash, info.FullBackingFilename, parent.DiskPath)
		}
	}
	return nil
}

func importedLayerError(source string, cause error) error {
	code := diagnostic.CodeCorrupt
	summary := "image artifact layer chain is invalid"
	hint := "obtain a complete artifact exported by a compatible vm version"
	if errors.Is(cause, qemuimg.ErrNotInstalled) {
		code = diagnostic.CodeUnavailable
		summary = "image artifact layer chain could not be inspected"
		hint = "install qemu-utils and retry"
	}
	return &diagnostic.Error{Code: code, Summary: summary, Fields: []diagnostic.Field{{Label: "source", Value: source}}, Hint: hint, Cause: cause}
}

func writeArtifactFile(ctx context.Context, path string, write func(io.Writer) error) (returnErr error) {
	directory := filepath.Dir(path)
	temporary, err := os.CreateTemp(directory, ".vm-image-export-")
	if err != nil {
		return err
	}
	temporaryPath := temporary.Name()
	defer func() {
		if cleanupErr := os.Remove(temporaryPath); cleanupErr != nil && !errors.Is(cleanupErr, os.ErrNotExist) {
			returnErr = diagnostic.WithRelated(returnErr, cleanupErr)
		}
	}()
	if err := temporary.Chmod(0o600); err != nil {
		return diagnostic.WithRelated(err, temporary.Close())
	}
	writeErr := write(temporary)
	if writeErr == nil {
		writeErr = temporary.Sync()
	}
	if closeErr := temporary.Close(); writeErr == nil {
		writeErr = closeErr
	}
	if writeErr != nil {
		return writeErr
	}
	if err := action.Do(ctx, "publish exported image artifact", func() error {
		return os.Link(temporaryPath, path)
	}); err != nil {
		return err
	}
	if err := action.Do(ctx, "remove temporary exported image artifact", func() error {
		return os.Remove(temporaryPath)
	}); err != nil {
		rollbackErr := action.Do(context.WithoutCancel(ctx), "roll back exported image artifact", func() error {
			return os.Remove(path)
		})
		if errors.Is(rollbackErr, os.ErrNotExist) {
			rollbackErr = nil
		}
		return diagnostic.WithRelated(err, rollbackErr)
	}
	directoryFile, err := os.Open(directory) // #nosec G304 -- directory is the managed export destination being durably synchronized
	if err != nil {
		return err
	}
	syncErr := directoryFile.Sync()
	closeErr := directoryFile.Close()
	if syncErr != nil {
		return syncErr
	}
	return closeErr
}

func importOpenError(path string, cause error) error {
	code := diagnostic.CodeUnavailable
	summary := "image artifact cannot be opened"
	hint := "verify the artifact path and its permissions"
	if errors.Is(cause, os.ErrNotExist) {
		code, summary = diagnostic.CodeNotFound, "image artifact was not found"
		hint = "correct the artifact path or use '-' to read from standard input"
	} else if errors.Is(cause, os.ErrPermission) {
		code, summary = diagnostic.CodePermission, "image artifact cannot be read"
	}
	return &diagnostic.Error{
		Code: code, Summary: summary, Fields: []diagnostic.Field{{Label: "expected path", Value: path}}, Hint: hint, Cause: cause,
	}
}

func exportError(target, destination string, cause error) error {
	code := diagnostic.CodeUnavailable
	summary := "image artifact could not be exported"
	hint := "verify the destination directory and available space"
	if errors.Is(cause, os.ErrExist) {
		code, summary = diagnostic.CodeConflict, "image artifact destination already exists"
		hint = "choose a different destination or remove the existing file"
	} else if errors.Is(cause, os.ErrPermission) {
		code, summary = diagnostic.CodePermission, "image artifact destination is not writable"
		hint = "choose a writable destination or correct its permissions"
	}
	return &diagnostic.Error{
		Code: code, Summary: summary,
		Fields: []diagnostic.Field{{Label: "image", Value: target}, {Label: "destination", Value: destination}},
		Hint:   hint, Cause: cause,
	}
}
