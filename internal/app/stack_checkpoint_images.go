// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES.
// SPDX-License-Identifier: MIT
package app

import (
	"context"
	"errors"

	"github.com/NVIDIA/vmctl/internal/devicepackage"
	"github.com/NVIDIA/vmctl/internal/identifier"
	"github.com/NVIDIA/vmctl/internal/ociregistry"
	"github.com/NVIDIA/vmctl/internal/stackbundle"
	registryname "github.com/google/go-containerregistry/pkg/name"
)

func checkpointDeviceImageResolver(packages *devicepackage.Service) func(context.Context, string) (stackbundle.DeviceImageReplacement, error) {
	return func(ctx context.Context, image string) (stackbundle.DeviceImageReplacement, error) {
		var empty stackbundle.DeviceImageReplacement
		ref, err := ociregistry.ParseReference(image, false)
		if err != nil {
			return empty, err
		}
		entry, err := packages.Resolve(ctx, ref.Name())
		if errors.Is(err, identifier.ErrNotFound) {
			if digest, ok := ref.(registryname.Digest); ok {
				entry, err = packages.Resolve(ctx, digest.DigestStr())
			}
		}
		if err != nil {
			return empty, err
		}
		return stackbundle.DeviceImageReplacement{
			Reference: ref.Context().Digest(entry.Digest).Name(), Digest: entry.Digest,
			Library: entry.LibraryPath, Descriptor: entry.Metadata.Device,
		}, nil
	}
}
