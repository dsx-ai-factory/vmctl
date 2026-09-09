// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package image

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/internal/identifier"
	"github.com/nvidia-dev/vmctl/internal/identity"
	"github.com/nvidia-dev/vmctl/internal/state"
)

func TestImageBuildPreflightPreservesDefaultFailureBundle(t *testing.T) {
	for _, missingRecipe := range []bool{true, false} {
		name, phase, summary, cause := "parent", "resolve parent", "image recipe parent is unavailable", identifier.ErrNotFound
		if missingRecipe {
			name, phase, summary, cause = "recipe", "inspect recipe", "image recipe is unavailable", os.ErrNotExist
		}
		t.Run(name, func(t *testing.T) {
			t.Setenv("VM_SUBCOMMAND_DEBUG_DIR", "")
			store := state.MustNew(t.TempDir())
			t.Cleanup(func() {
				if err := store.Close(); err != nil {
					t.Error(err)
				}
			})
			directory := t.TempDir()
			builder := &recipeImageBuilder{
				recipe: domain.ImageRecipe{Parent: "library/missing"},
				imageBuilderFunc: func(context.Context, string, map[string]string, *domain.Image, domain.ImageRecipe) (domain.Image, error) {
					t.Fatal("builder ran after failed preflight")
					return domain.Image{}, nil
				},
			}
			if missingRecipe {
				builder.inspectErr = &diagnostic.Error{
					Code: diagnostic.CodeNotFound, Summary: summary,
					Fields: []diagnostic.Field{{Label: "expected path", Value: filepath.Join(directory, "Image.pkr.hcl")}},
					Cause:  os.ErrNotExist,
				}
			}
			_, err := NewImageService(store, nil, builder).Build(t.Context(), BuildRequest{Tag: "app", Directory: directory})
			if !errors.Is(err, cause) {
				t.Fatalf("preflight error = %v, want wrapped %v", err, cause)
			}
			primary := diagnostic.Primary(err)
			if primary == nil || primary.Summary != summary {
				t.Fatalf("primary diagnostic = %#v, want %q", primary, summary)
			}
			path := imageBuildFailureField(t, primary, "failure bundle")
			if got := imageBuildFailureField(t, primary, "phase"); got != phase {
				t.Fatalf("failure phase = %q, want %q", got, phase)
			}
			wantDirectory := filepath.Join(store.Dir(), "failures", "image-build")
			if filepath.Dir(path) != wantDirectory {
				t.Fatalf("bundle path = %q, want a file under %q", path, wantDirectory)
			}
			if !strings.Contains(err.Error(), "failure bundle: "+path) {
				t.Fatalf("diagnostic did not print its preserved bundle path: %v", err)
			}
			contents, readErr := os.ReadFile(path)
			if readErr != nil {
				t.Fatalf("read failure bundle after Build returned: %v", readErr)
			}
			if !strings.Contains(string(contents), summary) || !strings.Contains(string(contents), phase) {
				t.Fatalf("bundle omits preflight diagnosis: %s", contents)
			}
			for _, expected := range []struct {
				path string
				mode os.FileMode
			}{{path: path, mode: 0o600}, {path: wantDirectory, mode: 0o700}} {
				info, statErr := os.Stat(expected.path)
				if statErr != nil {
					t.Fatal(statErr)
				}
				if info.Mode().Perm() != expected.mode {
					t.Fatalf("%s permissions = %o, want %o", expected.path, info.Mode().Perm(), expected.mode)
				}
			}
		})
	}
}

type publicationRecordingStore struct {
	*state.Store
	publicationAttempted bool
}

func (s *publicationRecordingStore) PublishImage(ctx context.Context, image domain.Image) (domain.Image, error) {
	s.publicationAttempted = true
	return s.Store.PublishImage(ctx, image)
}

func TestImageBuildDoesNotPublishBuilderResultAfterCancellation(t *testing.T) {
	store := &publicationRecordingStore{Store: state.MustNew(t.TempDir())}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	source := filepath.Join(t.TempDir(), "built.qcow2")
	if err := os.WriteFile(source, []byte("completed builder output"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	builder := imageBuilderFunc(func(context.Context, string, map[string]string, *domain.Image, domain.ImageRecipe) (domain.Image, error) {
		cancel()
		return domain.Image{DiskPath: source, Format: "qcow2", Arch: "x86_64"}, nil
	})
	service := NewImageService(store, nil, builder)
	service.ensureIdentity = func(context.Context, string) (identity.Identity, error) {
		return identity.Identity{PublicKey: "ssh-ed25519 public", PrivateKeyPath: "/keys/private"}, nil
	}
	service.newIdentifier = func() (string, error) { return testImageID, nil }
	_, err := service.Build(ctx, BuildRequest{Tag: "canceled/base", Directory: testBuildDirectory(t, "recipe")})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Build error = %v, want cancellation", err)
	}
	if store.publicationAttempted {
		t.Fatal("canceled builder result entered image publication")
	}
	images, listErr := store.ListImages(t.Context())
	if listErr != nil {
		t.Fatal(listErr)
	}
	if len(images) != 0 {
		t.Fatalf("images after canceled build = %#v, want no published image", images)
	}
	primary := diagnostic.Primary(err)
	path := imageBuildFailureField(t, primary, "failure bundle")
	if _, statErr := os.Stat(path); statErr != nil {
		t.Fatalf("cancellation did not preserve its failure bundle: %v", statErr)
	}
}

func imageBuildFailureField(t *testing.T, diagnosticError *diagnostic.Error, label string) string {
	t.Helper()
	if diagnosticError != nil {
		for _, field := range diagnosticError.Fields {
			if field.Label == label {
				return field.Value
			}
		}
	}
	t.Fatalf("diagnostic %#v has no %q field", diagnosticError, label)
	return ""
}

// Normalize only the random bundle filename. Every other diagnostic field is
// retained for exact-output assertions, and the advertised artifact must exist
// with private permissions before its path is normalized.
func normalizedImageBuildFailure(t *testing.T, err error, expectedPhase string) string {
	t.Helper()
	if err == nil {
		t.Fatal("image build unexpectedly succeeded")
	}
	primary := diagnostic.Primary(err)
	path := imageBuildFailureField(t, primary, "failure bundle")
	if phase := imageBuildFailureField(t, primary, "phase"); phase != expectedPhase {
		t.Fatalf("build phase = %q, want %q", phase, expectedPhase)
	}
	for _, expected := range []struct {
		path string
		mode os.FileMode
	}{{path: path, mode: 0o600}, {path: filepath.Dir(path), mode: 0o700}} {
		info, statErr := os.Stat(expected.path)
		if statErr != nil {
			t.Fatalf("inspect preserved build failure: %v", statErr)
		}
		if info.Mode().Perm() != expected.mode {
			t.Fatalf("%s permissions = %o, want %o", expected.path, info.Mode().Perm(), expected.mode)
		}
	}
	return strings.Replace(err.Error(), "failure bundle: "+path, "failure bundle: <failure-bundle>", 1)
}
