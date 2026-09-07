// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ociregistry

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/go-containerregistry/pkg/name"
	registryserver "github.com/google/go-containerregistry/pkg/registry"
	registrytransport "github.com/google/go-containerregistry/pkg/v1/remote/transport"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/domain"
	vmimage "github.com/nvidia-dev/vmctl/internal/image"
	"github.com/nvidia-dev/vmctl/internal/state"
)

func TestTransferServicePushesAndPullsPublishedImage(t *testing.T) {
	host := newTestRegistry(t)
	reference, err := ParseReference(host+"/team/worker:v1", true)
	if err != nil {
		t.Fatal(err)
	}
	sourceDir := t.TempDir()
	sourceStore := state.MustNew(sourceDir)
	disk := filepath.Join(t.TempDir(), "disk.raw")
	if err := os.WriteFile(disk, []byte("registry image"), 0o600); err != nil {
		t.Fatal(err)
	}
	sourceImage, err := sourceStore.PublishImage(t.Context(), domain.Image{
		ID: "source-version", Tag: "demo/worker", DiskPath: disk,
		Format: "raw", Arch: "x86_64", CPUs: 2, MemoryMiB: 1024, CreatedAt: time.Now().UTC(),
	})
	if err != nil {
		t.Fatal(err)
	}
	imageService := vmimage.NewImageService(sourceStore, nil, nil)
	service := NewTransferService(sourceDir, imageService)
	service.newTransport = func() (Transport, error) { return Service{}, nil }
	var pushProgress []TransferProgress
	metadata, err := service.Push(t.Context(), PushRequest{
		Target: sourceImage.Tag, Reference: reference,
		Progress: func(progress TransferProgress) { pushProgress = append(pushProgress, progress) },
	})
	if err != nil {
		t.Fatal(err)
	}
	if metadata.VMHash != sourceImage.Hash || metadata.Arch != sourceImage.Arch || metadata.ManifestDigest == "" {
		t.Fatalf("push metadata = %#v", metadata)
	}
	wantPushProgress := []TransferProgress{
		{Phase: TransferExporting, Target: sourceImage.Tag, Reference: reference.Name()},
		{Phase: TransferPushing, Target: sourceImage.Tag, Reference: reference.Name()},
	}
	if !reflect.DeepEqual(pushProgress, wantPushProgress) {
		t.Fatalf("push progress = %#v, want %#v", pushProgress, wantPushProgress)
	}
	assertEmptyTransferWorkspace(t, sourceDir)

	pullReference, err := ParseReference(host+"/team/worker:v1", false)
	if err != nil {
		t.Fatal(err)
	}
	destinationDir := t.TempDir()
	destinationStore := state.MustNew(destinationDir)
	destinationImages := vmimage.NewImageService(destinationStore, nil, nil)
	puller := NewTransferService(destinationDir, destinationImages)
	puller.newTransport = func() (Transport, error) { return Service{}, nil }
	var pullProgress []TransferProgress
	result, err := puller.Pull(t.Context(), PullRequest{
		Reference: pullReference,
		Progress:  func(progress TransferProgress) { pullProgress = append(pullProgress, progress) },
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Image.Tag != "worker" || result.Image.Hash != sourceImage.Hash || result.Metadata.ManifestDigest != metadata.ManifestDigest {
		t.Fatalf("pull result = %#v", result)
	}
	wantPullProgress := []TransferProgress{{Phase: TransferPulling, Reference: pullReference.Name()}}
	if !reflect.DeepEqual(pullProgress, wantPullProgress) {
		t.Fatalf("pull progress = %#v, want %#v", pullProgress, wantPullProgress)
	}
	assertEmptyTransferWorkspace(t, destinationDir)
}

func TestTransferServiceInspectsWithoutImageStorage(t *testing.T) {
	reference := name.MustParseReference("registry.example.com/team/worker:v1")
	want := Metadata{VMHash: "sha256:" + strings.Repeat("a", 64), ManifestDigest: "sha256:" + strings.Repeat("b", 64)}
	transport := &fakeTransport{inspectMetadata: want}
	service := TransferService{
		PullTimeout:  time.Minute,
		newTransport: func() (Transport, error) { return transport, nil },
	}
	got, err := service.Inspect(t.Context(), InspectRequest{Reference: reference})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Inspect() = %#v, want %#v", got, want)
	}
}

func TestTransferServiceClassifiesPushConflictAndCleansWorkspace(t *testing.T) {
	reference, err := ParseReference("registry.example.com/team/worker:v1", true)
	if err != nil {
		t.Fatal(err)
	}
	stateDir := t.TempDir()
	images := &fakeImageTransfer{image: domain.Image{Tag: "base", Hash: "sha256:vm", Arch: "x86_64"}}
	transport := &fakeTransport{pushErr: &TagConflictError{Existing: "sha256:existing", Wanted: "sha256:wanted"}}
	service := NewTransferService(stateDir, images)
	service.newTransport = func() (Transport, error) { return transport, nil }

	_, err = service.Push(t.Context(), PushRequest{Target: "base", Reference: reference})
	const want = "image could not be pushed\n  remote reference: registry.example.com/team/worker:v1\n  existing manifest: sha256:existing\n  requested manifest: sha256:wanted\n  hint: retry with '--replace' to move the existing remote tag"
	if err == nil || err.Error() != want {
		t.Fatalf("Push() error = %q, want %q", err, want)
	}
	assertEmptyTransferWorkspace(t, stateDir)
}

func TestTransferServiceRendersClassifiedRegistryPushFailures(t *testing.T) {
	reference, err := ParseReference("registry.example.com/team/worker:v1", true)
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name  string
		cause error
		code  diagnostic.Code
		want  string
	}{
		{
			name: "permission denied",
			cause: &registrytransport.Error{StatusCode: http.StatusForbidden, Errors: []registrytransport.Diagnostic{{
				Code: registrytransport.DeniedErrorCode, Message: "server detail must not be rendered",
			}}},
			code: diagnostic.CodePermission,
			want: "image could not be pushed\n" +
				"  remote reference: registry.example.com/team/worker:v1\n" +
				"  registry response: HTTP 403 Forbidden\n" +
				"  registry error codes: DENIED\n" +
				"  hint: run 'vm image login registry.example.com' with credentials authorized for this repository",
		},
		{
			name: "rate limited",
			cause: &registrytransport.Error{StatusCode: http.StatusTooManyRequests, Errors: []registrytransport.Diagnostic{{
				Code: registrytransport.TooManyRequestsErrorCode,
			}}},
			code: diagnostic.CodeUnavailable,
			want: "image could not be pushed\n" +
				"  remote reference: registry.example.com/team/worker:v1\n" +
				"  registry response: HTTP 429 Too Many Requests\n" +
				"  registry error codes: TOOMANYREQUESTS\n" +
				"  hint: wait for the registry rate limit to reset and retry",
		},
		{
			name: "registry unavailable",
			cause: &registrytransport.Error{StatusCode: http.StatusServiceUnavailable, Errors: []registrytransport.Diagnostic{{
				Code: registrytransport.UnavailableErrorCode,
			}}},
			code: diagnostic.CodeUnavailable,
			want: "image could not be pushed\n" +
				"  remote reference: registry.example.com/team/worker:v1\n" +
				"  registry response: HTTP 503 Service Unavailable\n" +
				"  registry error codes: UNAVAILABLE\n" +
				"  hint: retry after the registry service recovers",
		},
		{
			name: "manifest rejected",
			cause: &registrytransport.Error{StatusCode: http.StatusBadRequest, Errors: []registrytransport.Diagnostic{{
				Code: registrytransport.ManifestInvalidErrorCode,
			}}},
			code: diagnostic.CodeCorrupt,
			want: "image could not be pushed\n" +
				"  remote reference: registry.example.com/team/worker:v1\n" +
				"  registry response: HTTP 400 Bad Request\n" +
				"  registry error codes: MANIFEST_INVALID\n" +
				"  hint: rebuild the local image and verify the registry accepts OCI image manifests",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			stateDir := t.TempDir()
			service := NewTransferService(stateDir, &fakeImageTransfer{image: domain.Image{Tag: "base", Hash: "sha256:vm", Arch: "x86_64"}})
			service.newTransport = func() (Transport, error) { return &fakeTransport{pushErr: test.cause}, nil }

			_, pushErr := service.Push(t.Context(), PushRequest{Target: "base", Reference: reference})
			if pushErr == nil || pushErr.Error() != test.want {
				t.Fatalf("Push() error = %q, want %q", pushErr, test.want)
			}
			if !diagnostic.IsCode(pushErr, test.code) {
				t.Fatalf("Push() error code = %v, want %s", pushErr, test.code)
			}
			if !errors.Is(pushErr, test.cause) {
				t.Fatalf("Push() error does not preserve cause: %v", pushErr)
			}
			if strings.Contains(pushErr.Error(), "server detail") {
				t.Fatalf("Push() error exposes unclassified registry response text: %v", pushErr)
			}
			assertEmptyTransferWorkspace(t, stateDir)
		})
	}
}

func TestTransferServiceRendersUnclassifiedRegistryPushCause(t *testing.T) {
	reference, err := ParseReference("registry.example.com/team/worker:v1", true)
	if err != nil {
		t.Fatal(err)
	}
	cause := errors.New("write remote image: dial tcp: network is unreachable")
	stateDir := t.TempDir()
	service := NewTransferService(stateDir, &fakeImageTransfer{image: domain.Image{Tag: "base", Hash: "sha256:vm", Arch: "x86_64"}})
	service.newTransport = func() (Transport, error) { return &fakeTransport{pushErr: cause}, nil }

	_, pushErr := service.Push(t.Context(), PushRequest{Target: "base", Reference: reference})
	want := "image could not be pushed\n" +
		"  remote reference: registry.example.com/team/worker:v1\n" +
		"  system error: write remote image: dial tcp: network is unreachable"
	if pushErr == nil || pushErr.Error() != want {
		t.Fatalf("Push() error = %q, want %q", pushErr, want)
	}
	if !errors.Is(pushErr, cause) {
		t.Fatalf("Push() error does not preserve cause: %v", pushErr)
	}
	assertEmptyTransferWorkspace(t, stateDir)
}

func TestTransferServicePullUsesRemoteMetadataAndDefaultName(t *testing.T) {
	reference, err := ParseReference("registry.example.com/team/worker:v1", false)
	if err != nil {
		t.Fatal(err)
	}
	stateDir := t.TempDir()
	images := &fakeImageTransfer{imported: domain.Image{ID: "pulled", Tag: "worker", Hash: "sha256:vm"}}
	transport := &fakeTransport{pullMetadata: Metadata{VMHash: "sha256:vm", Arch: "aarch64"}}
	service := NewTransferService(stateDir, images)
	service.newTransport = func() (Transport, error) { return transport, nil }

	result, err := service.Pull(t.Context(), PullRequest{Reference: reference, Replace: true})
	if err != nil {
		t.Fatal(err)
	}
	if result.Image.ID != "pulled" || images.importRequest.Tag != "worker" || !images.importRequest.Replace ||
		images.importRequest.SourceLabel != reference.Name() || images.importRequest.ExpectedHash != "sha256:vm" ||
		images.importRequest.ExpectedArch != "aarch64" {
		t.Fatalf("pull result/request = %#v / %#v", result, images.importRequest)
	}
	assertEmptyTransferWorkspace(t, stateDir)
}

func TestTransferServiceRejectsUninitializedDependency(t *testing.T) {
	reference, err := ParseReference("registry.example.com/team/worker:v1", true)
	if err != nil {
		t.Fatal(err)
	}
	_, err = (TransferService{}).Push(t.Context(), PushRequest{Target: "base", Reference: reference})
	const want = "registry transfer service is unavailable\n  problem: state directory is unavailable"
	if err == nil || err.Error() != want {
		t.Fatalf("Push() error = %q, want %q", err, want)
	}
}

func TestTransferServicePushRetainsArtifactCloseFailure(t *testing.T) {
	reference, err := ParseReference("registry.example.com/team/worker:v1", true)
	if err != nil {
		t.Fatal(err)
	}
	primary := errors.New("artifact export failed")
	service := NewTransferService(t.TempDir(), &fakeImageTransfer{
		image:    domain.Image{Tag: "base", Hash: "sha256:vm", Arch: "x86_64"},
		writeErr: primary,
	})
	service.openFile = func(string, int, os.FileMode) (*os.File, error) {
		file, createErr := os.CreateTemp(t.TempDir(), "closed-artifact-")
		if createErr != nil {
			return nil, createErr
		}
		if closeErr := file.Close(); closeErr != nil {
			return nil, closeErr
		}
		return file, nil
	}

	_, err = service.Push(t.Context(), PushRequest{Target: "base", Reference: reference})
	if !errors.Is(err, primary) || !errors.Is(err, os.ErrClosed) {
		t.Fatalf("Push() error = %v, want export and close failures", err)
	}
}

func TestTransferServicePullRetainsArtifactCloseFailure(t *testing.T) {
	reference, err := ParseReference("registry.example.com/team/worker:v1", false)
	if err != nil {
		t.Fatal(err)
	}
	primary := errors.New("artifact import failed")
	images := &fakeImageTransfer{importErr: primary}
	transport := &fakeTransport{}
	service := NewTransferService(t.TempDir(), images)
	service.newTransport = func() (Transport, error) { return transport, nil }
	service.open = func(path string) (*os.File, error) {
		file, openErr := os.Open(path)
		if openErr != nil {
			return nil, openErr
		}
		if closeErr := file.Close(); closeErr != nil {
			return nil, closeErr
		}
		return file, nil
	}

	_, err = service.Pull(t.Context(), PullRequest{Reference: reference})
	if !errors.Is(err, primary) || !errors.Is(err, os.ErrClosed) {
		t.Fatalf("Pull() error = %v, want import and close failures", err)
	}
}

type fakeImageTransfer struct {
	image         domain.Image
	imported      domain.Image
	importRequest vmimage.ArtifactImportRequest
	writeErr      error
	importErr     error
}

func (f *fakeImageTransfer) ResolveExport(context.Context, string) (domain.Image, error) {
	return f.image, nil
}

func (f *fakeImageTransfer) WriteArtifact(_ context.Context, _ domain.Image, output io.Writer) error {
	if f.writeErr != nil {
		return f.writeErr
	}
	_, err := io.WriteString(output, "artifact")
	return err
}

func (f *fakeImageTransfer) ImportArtifact(_ context.Context, request vmimage.ArtifactImportRequest) (domain.Image, error) {
	f.importRequest = request
	if f.importErr != nil {
		return domain.Image{}, f.importErr
	}
	if _, err := io.Copy(io.Discard, request.Source); err != nil {
		return domain.Image{}, err
	}
	return f.imported, nil
}

type fakeTransport struct {
	pushMetadata    Metadata
	pushErr         error
	pullMetadata    Metadata
	pullErr         error
	inspectMetadata Metadata
	inspectErr      error
}

func (f *fakeTransport) Push(context.Context, name.Reference, string, string, string, bool) (Metadata, error) {
	return f.pushMetadata, f.pushErr
}

func (f *fakeTransport) Pull(_ context.Context, _ name.Reference, destination string) (Metadata, error) {
	if f.pullErr != nil {
		return Metadata{}, f.pullErr
	}
	if err := os.WriteFile(destination, []byte("artifact"), 0o600); err != nil {
		return Metadata{}, err
	}
	return f.pullMetadata, nil
}

func (f *fakeTransport) Inspect(context.Context, name.Reference) (Metadata, error) {
	return f.inspectMetadata, f.inspectErr
}

func assertEmptyTransferWorkspace(t *testing.T, stateDir string) {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(stateDir, "tmp"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		names := make([]string, 0, len(entries))
		for _, entry := range entries {
			names = append(names, entry.Name())
		}
		t.Fatalf("registry transfer workspace remains: %s", strings.Join(names, ", "))
	}
}

func newTestRegistry(t *testing.T) string {
	t.Helper()
	server := httptest.NewServer(registryserver.New())
	t.Cleanup(server.Close)
	return strings.TrimPrefix(server.URL, "http://")
}
