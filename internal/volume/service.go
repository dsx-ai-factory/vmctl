// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package volume owns durable raw block-image lifecycle. It never partitions,
// formats, or mounts a volume.
package volume

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/nvidia-dev/vmctl/internal/action"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/internal/identifier"
)

const blockFileName = "disk.raw"

type Store interface {
	Dir() string
	ListVolumes(context.Context) ([]domain.Volume, error)
	ResolveVolume(context.Context, string) (domain.Volume, error)
	AddVolume(context.Context, domain.Volume) error
	CompareAndSwapVolumePhase(context.Context, string, domain.VolumePhase, domain.VolumePhase) (domain.Volume, error)
	BeginVolumeRemoval(context.Context, string) (domain.Volume, error)
	RemoveDeletingVolume(context.Context, string) error
}

type Service struct {
	Store Store
}

func NewService(store Store) Service { return Service{Store: store} }

func Path(stateDir, id string) (string, error) {
	stateDir = filepath.Clean(strings.TrimSpace(stateDir))
	if stateDir == "." || !filepath.IsAbs(stateDir) {
		return "", invalidOperation("state directory is unavailable")
	}
	if id == "" || filepath.Base(id) != id || id == "." || id == ".." {
		return "", invalidOperation("volume identity is unsafe")
	}
	return filepath.Join(stateDir, "volumes", id, blockFileName), nil
}

// Ensure resumes an interrupted creation or creates a fresh sparse raw file.
func (s Service) Ensure(ctx context.Context, requested domain.Volume) (domain.Volume, error) {
	if s.Store == nil {
		return domain.Volume{}, invalidOperation("volume store is unavailable")
	}
	if requested.ID == "" || requested.Name == "" || requested.SizeBytes <= 0 ||
		(requested.Phase != domain.VolumeCreating && requested.Phase != domain.VolumeReady) {
		return domain.Volume{}, invalidOperation("volume creation request is incomplete")
	}
	expectedPath, err := Path(s.Store.Dir(), requested.ID)
	if err != nil {
		return domain.Volume{}, err
	}
	if requested.Path == "" {
		requested.Path = expectedPath
	}
	if requested.Path != expectedPath {
		return domain.Volume{}, invalidOperation("volume storage target changed")
	}

	volume, err := s.Store.ResolveVolume(ctx, requested.Name)
	if errors.Is(err, identifier.ErrNotFound) {
		if requested.Phase != domain.VolumeCreating {
			return domain.Volume{}, invalidOperation("saved volume is unavailable")
		}
		if err := s.Store.AddVolume(ctx, requested); err != nil {
			return domain.Volume{}, err
		}
		volume = requested
	} else if err != nil {
		return domain.Volume{}, err
	}
	if volume.ID != requested.ID || volume.Name != requested.Name || volume.Path != requested.Path ||
		volume.SizeBytes != requested.SizeBytes || volume.Stack != requested.Stack {
		return domain.Volume{}, &diagnostic.Error{
			Code: diagnostic.CodeConflict, Summary: "saved volume does not match the requested creation",
			Fields: []diagnostic.Field{{Label: "volume", Value: requested.Name}},
			Hint:   "inspect the saved volume before retrying",
		}
	}
	if volume.Phase == domain.VolumeDeleting {
		return domain.Volume{}, &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "volume deletion is in progress", Fields: []diagnostic.Field{{Label: "volume", Value: volume.Name}}, Hint: "finish deleting the volume before recreating it"}
	}
	if volume.Phase == domain.VolumeReady {
		if err := validateBlockFile(volume); err != nil {
			return domain.Volume{}, err
		}
		return volume, nil
	}
	if err := action.Do(ctx, "create volume storage directory", func() error {
		return os.MkdirAll(filepath.Dir(volume.Path), 0o700)
	}); err != nil {
		return domain.Volume{}, storageError(volume, "create storage directory", err)
	}
	if err := action.Do(ctx, "create sparse volume block file", func() error {
		return createSparseBlockFile(volume)
	}); err != nil {
		return domain.Volume{}, storageError(volume, "create sparse block file", err)
	}
	ready, err := s.Store.CompareAndSwapVolumePhase(ctx, volume.ID, domain.VolumeCreating, domain.VolumeReady)
	if err != nil {
		return domain.Volume{}, err
	}
	return ready, nil
}

func createSparseBlockFile(volume domain.Volume) (returnErr error) {
	if info, err := os.Lstat(volume.Path); err == nil {
		if !info.Mode().IsRegular() {
			return fmt.Errorf("existing volume path is not a regular file")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	file, err := os.OpenFile(volume.Path, os.O_CREATE|os.O_RDWR, 0o600) // #nosec G304 -- path is derived from the state directory and volume UUID
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := file.Close(); closeErr != nil {
			returnErr = errors.Join(returnErr, closeErr)
		}
	}()
	if err := file.Chmod(0o600); err != nil {
		return err
	}
	if err := file.Truncate(volume.SizeBytes); err != nil {
		return err
	}
	return file.Sync()
}

func validateBlockFile(volume domain.Volume) error {
	info, err := os.Lstat(volume.Path)
	if err != nil {
		return storageError(volume, "inspect block file", err)
	}
	if !info.Mode().IsRegular() || info.Size() != volume.SizeBytes {
		return &diagnostic.Error{
			Code: diagnostic.CodeCorrupt, Summary: "volume block file does not match saved state",
			Fields: []diagnostic.Field{{Label: "volume", Value: volume.Name}, {Label: "expected path", Value: volume.Path}, {Label: "expected size", Value: fmt.Sprintf("%d bytes", volume.SizeBytes)}},
			Hint:   "restore the volume block file before retrying",
		}
	}
	return nil
}

// Destroy records deletion intent before removing the exact UUID-owned path.
func (s Service) Destroy(ctx context.Context, target string) (domain.Volume, error) {
	if s.Store == nil {
		return domain.Volume{}, invalidOperation("volume store is unavailable")
	}
	volume, err := s.Store.BeginVolumeRemoval(ctx, target)
	if err != nil {
		return domain.Volume{}, err
	}
	expected, err := Path(s.Store.Dir(), volume.ID)
	if err != nil {
		return domain.Volume{}, err
	}
	if volume.Path != expected {
		return domain.Volume{}, invalidOperation("saved volume storage target is unsafe")
	}
	if err := action.Do(ctx, "remove volume block storage", func() error {
		err := os.RemoveAll(filepath.Dir(volume.Path))
		return err
	}); err != nil {
		return domain.Volume{}, storageError(volume, "remove block storage", err)
	}
	if err := s.Store.RemoveDeletingVolume(ctx, volume.ID); err != nil {
		return domain.Volume{}, err
	}
	return volume, nil
}

func storageError(volume domain.Volume, stage string, cause error) error {
	return &diagnostic.Error{
		Code: diagnostic.CodeUnavailable, Summary: "volume storage operation failed",
		Fields: []diagnostic.Field{{Label: "volume", Value: volume.Name}, {Label: "stage", Value: stage}, {Label: "expected path", Value: volume.Path}},
		Hint:   "inspect the volume path and retry", Cause: cause,
	}
}

func invalidOperation(problem string) error {
	return &diagnostic.Error{Code: diagnostic.CodeInternal, Summary: "volume operation is unavailable", Fields: []diagnostic.Field{{Label: "problem", Value: problem}}}
}
