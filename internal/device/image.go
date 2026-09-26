// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package device

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"

	registryname "github.com/google/go-containerregistry/pkg/name"
	"github.com/nvidia-dev/vmctl/internal/deviceartifact"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/internal/identifier"
	"github.com/nvidia-dev/vmctl/internal/ociregistry"
)

// EnsureImage pins a verified, host-compatible package to this device identity.
// Existing references retain their saved manifest digest. sharedMemoryBytes is
// the stack's declared shared-memory size for this device, or 0 for vmctl's
// own default (domain.SharedMemorySegmentSize).
func (s Service) EnsureImage(ctx context.Context, stack, name, image string, sharedMemoryBytes int, disableSharedMemory bool) (domain.VirtualDevice, error) {
	return s.prepareImage(ctx, stack, name, image, sharedMemoryBytes, disableSharedMemory, false)
}

// PrepareImage verifies a replacement without changing the saved device. New
// declarations are materialized normally; existing references remain pinned.
func (s Service) PrepareImage(ctx context.Context, stack, name, image string, sharedMemoryBytes int, disableSharedMemory bool) (domain.VirtualDevice, error) {
	return s.prepareImage(ctx, stack, name, image, sharedMemoryBytes, disableSharedMemory, true)
}

func (s Service) prepareImage(ctx context.Context, stack, name, image string, sharedMemoryBytes int, disableSharedMemory, allowUpdate bool) (_ domain.VirtualDevice, returnErr error) {
	release, err := s.Store.ClaimStackOperation(ctx, stack)
	if err != nil {
		return domain.VirtualDevice{}, err
	}
	defer func() { returnErr = errors.Join(returnErr, release()) }()
	if err := s.Store.CheckStackActive(ctx, stack); err != nil {
		return domain.VirtualDevice{}, err
	}
	var empty domain.VirtualDevice
	if !ValidName(name) {
		return empty, failure("invalid local device name", nil)
	}
	ref, err := ociregistry.ParseReference(image, false)
	if err != nil {
		return empty, failure("device image reference is invalid", err)
	}
	existing, err := s.Resolve(ctx, stack+"/"+name)
	if err != nil && !errors.Is(err, identifier.ErrNotFound) {
		return empty, err
	}
	if err == nil {
		if existing.Phase != "ready" {
			return empty, &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "device deletion is in progress", Fields: []diagnostic.Field{{Label: "device ID", Value: existing.ID}}, Hint: "retry 'vm stack down' to finish device cleanup"}
		}
		if existing.Build != "" || existing.SharedMemoryBytes != sharedMemoryBytes || existing.SharedMemoryDisabled != disableSharedMemory || (!allowUpdate && existing.Image != ref.Name()) {
			return empty, &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "device declaration changed", Hint: "run 'vm stack down' before rebuilding the device"}
		}
		if !deviceartifact.ValidDigest(existing.ImageDigest) {
			return empty, failure("device image digest is invalid", nil)
		}
	}
	if s.Packages == nil {
		return empty, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "device package management is unavailable"}
	}
	target := ref.Name()
	pullRef := ref
	if existing.ID != "" && existing.Image == ref.Name() {
		target = existing.ImageDigest
		pullRef = ref.Context().Digest(existing.ImageDigest)
	}
	entry, err := s.Packages.Resolve(ctx, target)
	if errors.Is(err, identifier.ErrNotFound) {
		// A package fetched by tag is also usable by its manifest digest,
		// even when that exact reference has not been pulled before. Keep
		// reference lookup first because index digests map to child manifests.
		if digest, ok := pullRef.(registryname.Digest); ok {
			entry, err = s.Packages.Resolve(ctx, digest.DigestStr())
		}
	}
	if errors.Is(err, identifier.ErrNotFound) || errors.Is(err, os.ErrNotExist) {
		entry, err = s.Packages.Pull(ctx, pullRef)
	}
	if err != nil {
		return empty, err
	}
	if existing.ID != "" && existing.Image != ref.Name() {
		if !reflect.DeepEqual(entry.Metadata.Device, existing.Descriptor) {
			return empty, &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "device image is incompatible with its saved identity",
				Fields: []diagnostic.Field{{Label: "device", Value: existing.Name}},
				Hint:   "use an image with the same device descriptor or run 'vm stack down' before recreating the device"}
		}
		machines, err := s.Store.List(ctx)
		if err != nil {
			return empty, err
		}
		for _, machine := range machines {
			for _, attachment := range machine.Devices {
				if attachment.DeviceID == existing.ID && !existing.Descriptor.Ports[attachment.Port].Chip {
					if err := checkImageGuest(entry.Metadata, machine); err != nil {
						return empty, err
					}
					break
				}
			}
		}
		existing.Image, existing.ImageDigest, existing.Library = ref.Name(), entry.Digest, entry.LibraryPath
		return existing, s.checkFilesystem(existing)
	}
	if existing.ID != "" {
		if entry.Digest != existing.ImageDigest || entry.LibraryPath != existing.Library || !reflect.DeepEqual(entry.Metadata.Device, existing.Descriptor) {
			return empty, failure("device image does not match its saved identity", nil)
		}
		return existing, s.checkFilesystem(existing)
	}
	id, err := identifier.New()
	if err != nil {
		return empty, unavailable("device identity could not be created", err)
	}
	d := domain.VirtualDevice{ID: id, Name: stack + "/" + name, Stack: stack, Image: ref.Name(), ImageDigest: entry.Digest, Library: entry.LibraryPath, Descriptor: entry.Metadata.Device, SharedMemoryBytes: sharedMemoryBytes, SharedMemoryDisabled: disableSharedMemory}
	directory := filepath.Join(s.Store.Dir(), "devices", id)
	if err := os.MkdirAll(directory, 0700); err != nil {
		return empty, unavailable("device artifact directory cannot be created", err)
	}
	if err := s.prepareFilesystem(d); err != nil {
		return empty, errors.Join(err, os.RemoveAll(directory))
	}
	if err := preparePorts(&d, directory); err != nil {
		return empty, errors.Join(err, os.RemoveAll(directory))
	}
	if err := s.Store.AddDevice(ctx, d); err != nil {
		return empty, errors.Join(err, os.RemoveAll(directory))
	}
	return s.Resolve(ctx, d.ID)
}
