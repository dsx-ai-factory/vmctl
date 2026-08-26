// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ociregistry

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/nvidia-dev/vmctl/internal/action"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/domain"
	vmimage "github.com/nvidia-dev/vmctl/internal/image"
	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
)

type ImageTransfer interface {
	ResolveExport(context.Context, string) (domain.Image, error)
	WriteArtifact(context.Context, domain.Image, io.Writer) error
	ImportArtifact(context.Context, vmimage.ArtifactImportRequest) (domain.Image, error)
}

type Transport interface {
	Push(context.Context, name.Reference, string, string, string, bool) (Metadata, error)
	Pull(context.Context, name.Reference, string) (Metadata, error)
}

type TransferPhase string

const (
	TransferExporting TransferPhase = "exporting"
	TransferPushing   TransferPhase = "pushing"
	TransferPulling   TransferPhase = "pulling"
)

type TransferProgress struct {
	Phase     TransferPhase
	Target    string
	Reference string
}

type ProgressObserver func(TransferProgress)

type PushRequest struct {
	Target    string
	Reference name.Reference
	Replace   bool
	Progress  ProgressObserver
}

type PullRequest struct {
	Reference name.Reference
	Tag       string
	Replace   bool
	Progress  ProgressObserver
}

type PullResult struct {
	Image    domain.Image
	Metadata Metadata
}

type TransferService struct {
	StateDir string
	Images   ImageTransfer
	Timeout  time.Duration

	newTransport func() (Transport, error)
	mkdirAll     func(string, os.FileMode) error
	mkdirTemp    func(string, string) (string, error)
	removeAll    func(string) error
	openFile     func(string, int, os.FileMode) (*os.File, error)
	open         func(string) (*os.File, error)
}

func NewTransferService(stateDir string, images ImageTransfer) TransferService {
	return TransferService{
		StateDir: stateDir, Images: images, Timeout: 2 * time.Hour,
		newTransport: defaultTransport, mkdirAll: os.MkdirAll, mkdirTemp: os.MkdirTemp,
		removeAll: os.RemoveAll, openFile: os.OpenFile, open: os.Open,
	}
}

func defaultTransport() (Transport, error) {
	store, err := DefaultCredentialStore()
	if err != nil {
		return nil, err
	}
	return Service{Keychain: StoreKeychain{Store: store, Fallback: authn.DefaultKeychain}}, nil
}

func (s TransferService) Push(ctx context.Context, request PushRequest) (_ Metadata, returnErr error) {
	if err := s.validate(request.Reference); err != nil {
		return Metadata{}, err
	}
	if request.Target == "" {
		return Metadata{}, invalidTransfer("image push target is empty")
	}
	operationContext, cancel := s.operationContext(ctx)
	defer cancel()
	image, err := s.Images.ResolveExport(operationContext, request.Target)
	if err != nil {
		return Metadata{}, err
	}
	temporary, err := s.temporaryDirectory("push")
	if err != nil {
		return Metadata{}, err
	}
	defer func() {
		if cleanupErr := s.removeAll(temporary); cleanupErr != nil {
			cleanup := transferCleanupError(temporary, cleanupErr)
			if returnErr == nil {
				returnErr = cleanup
			} else {
				returnErr = diagnostic.WithRelated(returnErr, cleanup)
			}
		}
	}()
	artifactPath := filepath.Join(temporary, "image.vmi")
	artifact, err := s.openFile(artifactPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return Metadata{}, temporaryError(temporary, err)
	}
	observe(request.Progress, TransferProgress{Phase: TransferExporting, Target: request.Target, Reference: request.Reference.Name()})
	writeErr := s.Images.WriteArtifact(operationContext, image, artifact)
	if writeErr == nil {
		writeErr = artifact.Sync()
	}
	writeErr = diagnostic.WithRelated(writeErr, artifact.Close())
	if writeErr != nil {
		return Metadata{}, operationError("image could not be prepared for registry push", request.Reference, writeErr)
	}
	transport, err := s.newTransport()
	if err != nil {
		return Metadata{}, credentialError("registry credentials could not be loaded", request.Reference.Context().RegistryStr(), err)
	}
	observe(request.Progress, TransferProgress{Phase: TransferPushing, Target: request.Target, Reference: request.Reference.Name()})
	metadata, err := action.DoValue(operationContext, "publish image to OCI registry", func() (Metadata, error) {
		return transport.Push(operationContext, request.Reference, artifactPath, image.Hash, image.Arch, request.Replace)
	})
	if err != nil {
		return Metadata{}, operationError("image could not be pushed", request.Reference, err)
	}
	return metadata, nil
}

func (s TransferService) Pull(ctx context.Context, request PullRequest) (_ PullResult, returnErr error) {
	if err := s.validate(request.Reference); err != nil {
		return PullResult{}, err
	}
	operationContext, cancel := s.operationContext(ctx)
	defer cancel()
	temporary, err := s.temporaryDirectory("pull")
	if err != nil {
		return PullResult{}, err
	}
	defer func() {
		if cleanupErr := s.removeAll(temporary); cleanupErr != nil {
			cleanup := transferCleanupError(temporary, cleanupErr)
			if returnErr == nil {
				returnErr = cleanup
			} else {
				returnErr = diagnostic.WithRelated(returnErr, cleanup)
			}
		}
	}()
	transport, err := s.newTransport()
	if err != nil {
		return PullResult{}, credentialError("registry credentials could not be loaded", request.Reference.Context().RegistryStr(), err)
	}
	observe(request.Progress, TransferProgress{Phase: TransferPulling, Reference: request.Reference.Name()})
	artifactPath := filepath.Join(temporary, "image.vmi")
	metadata, err := action.DoValue(operationContext, "download image from OCI registry", func() (Metadata, error) {
		return transport.Pull(operationContext, request.Reference, artifactPath)
	})
	if err != nil {
		return PullResult{}, operationError("image could not be pulled", request.Reference, err)
	}
	artifact, err := s.open(artifactPath)
	if err != nil {
		return PullResult{}, temporaryError(temporary, err)
	}
	tag := request.Tag
	if tag == "" {
		tag = LocalName(request.Reference)
	}
	published, publishErr := s.Images.ImportArtifact(operationContext, vmimage.ArtifactImportRequest{
		Source: artifact, SourceLabel: request.Reference.Name(), Tag: tag, Replace: request.Replace,
		ExpectedHash: metadata.VMHash, ExpectedArch: metadata.Arch,
	})
	closeErr := artifact.Close()
	if publishErr != nil {
		return PullResult{}, diagnostic.WithRelated(publishErr, closeErr)
	}
	if closeErr != nil {
		return PullResult{}, temporaryError(temporary, closeErr)
	}
	return PullResult{Image: published, Metadata: metadata}, nil
}

func (s TransferService) validate(reference name.Reference) error {
	if s.StateDir == "" {
		return invalidTransfer("state directory is unavailable")
	}
	if s.Images == nil {
		return invalidTransfer("image transfer service is unavailable")
	}
	if reference == nil {
		return invalidTransfer("registry reference is unavailable")
	}
	if s.newTransport == nil || s.mkdirAll == nil || s.mkdirTemp == nil || s.removeAll == nil || s.openFile == nil || s.open == nil {
		return invalidTransfer("registry transfer dependencies are unavailable")
	}
	return nil
}

func (s TransferService) operationContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if s.Timeout <= 0 {
		return context.WithCancel(ctx)
	}
	return context.WithTimeout(ctx, s.Timeout)
}

func (s TransferService) temporaryDirectory(operation string) (string, error) {
	parent := filepath.Join(s.StateDir, "tmp")
	if err := s.mkdirAll(parent, 0o700); err != nil {
		return "", temporaryError(parent, err)
	}
	directory, err := s.mkdirTemp(parent, ".registry-"+operation+"-")
	if err != nil {
		return "", temporaryError(parent, err)
	}
	return directory, nil
}

func observe(observer ProgressObserver, progress TransferProgress) {
	if observer != nil {
		observer(progress)
	}
}

func invalidTransfer(problem string) error {
	return &diagnostic.Error{
		Code: diagnostic.CodeInternal, Summary: "registry transfer service is unavailable",
		Fields: []diagnostic.Field{{Label: "problem", Value: problem}},
	}
}

func credentialError(summary, registry string, cause error) error {
	return &diagnostic.Error{
		Code: diagnostic.CodeUnavailable, Summary: summary,
		Fields: []diagnostic.Field{{Label: "registry", Value: registry}},
		Hint:   "inspect the owner-only vm registry credential file and retry", Cause: cause,
	}
}

func temporaryError(path string, cause error) error {
	return &diagnostic.Error{
		Code: diagnostic.CodeUnavailable, Summary: "temporary registry transfer storage is unavailable",
		Fields: []diagnostic.Field{{Label: "expected path", Value: path}},
		Hint:   "verify the state directory permissions and available space", Cause: cause,
	}
}

func transferCleanupError(path string, cause error) error {
	return &diagnostic.Error{
		Code: diagnostic.CodeUnavailable, Summary: "temporary registry transfer storage could not be removed",
		Fields: []diagnostic.Field{{Label: "expected path", Value: path}, {Label: "transfer state", Value: "the registry or local image operation may have completed"}},
		Hint:   "inspect the reported transfer result before retrying", Cause: cause,
	}
}

func operationError(summary string, reference name.Reference, cause error) error {
	code := diagnostic.CodeUnavailable
	hint := "verify registry reachability and retry"
	fields := []diagnostic.Field{{Label: "remote reference", Value: reference.Name()}}
	var conflict *TagConflictError
	switch {
	case errors.As(cause, &conflict):
		code, hint = diagnostic.CodeConflict, "retry with '--replace' to move the existing remote tag"
		fields = append(fields,
			diagnostic.Field{Label: "existing manifest", Value: conflict.Existing},
			diagnostic.Field{Label: "requested manifest", Value: conflict.Wanted})
	case IsUnauthorized(cause):
		code = diagnostic.CodePermission
		hint = fmt.Sprintf("run 'vm image login %s' with credentials authorized for this repository", reference.Context().RegistryStr())
	case IsNotFound(cause):
		code, hint = diagnostic.CodeNotFound, "verify the repository, tag, or digest and retry"
	}
	return &diagnostic.Error{Code: code, Summary: summary, Fields: fields, Hint: hint, Cause: cause}
}
