// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package disk

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"github.com/nvidia-dev/vmctl/internal/action"
	toolqemuimg "github.com/nvidia-dev/vmctl/internal/clients/qemuimg"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/domain"
)

type Cloner interface {
	Clone(context.Context, domain.Image, string) (string, error)
	Copy(context.Context, string, string) (string, error)
}

type ClonerService struct {
	Client toolqemuimg.Client
}

func NewCloner(client toolqemuimg.Client) ClonerService {
	return ClonerService{Client: client}
}

func (q ClonerService) Copy(ctx context.Context, source, machineDir string) (string, error) {
	if err := action.Do(ctx, "create machine storage directory", func() error {
		return os.MkdirAll(machineDir, 0o700)
	}); err != nil {
		return "", diskPathError("machine storage directory cannot be created", machineDir, err)
	}
	destination := filepath.Join(machineDir, "disk.qcow2")
	if err := q.client().Convert(ctx, toolqemuimg.ConvertRequest{Source: source, Destination: destination, Format: "qcow2"}); err != nil {
		return "", diskToolError("machine disk could not be copied", destination, err)
	}
	return destination, nil
}

func (q ClonerService) Clone(ctx context.Context, image domain.Image, machineDir string) (string, error) {
	if err := action.Do(ctx, "create machine storage directory", func() error {
		return os.MkdirAll(machineDir, 0o700)
	}); err != nil {
		return "", diskPathError("machine storage directory cannot be created", machineDir, err)
	}
	destination := filepath.Join(machineDir, "disk.qcow2")
	if err := q.client().CreateOverlay(ctx, toolqemuimg.OverlayRequest{
		BackingPath: image.DiskPath, BackingFormat: image.Format,
		Destination: destination, Format: "qcow2",
	}); err != nil {
		structured := diskToolError("machine disk overlay could not be created", destination, err)
		structured.Fields = append([]diagnostic.Field{{Label: "image", Value: image.Tag}}, structured.Fields...)
		return "", structured
	}
	return destination, nil
}

func (q ClonerService) client() toolqemuimg.Client {
	if q.Client == nil {
		return toolqemuimg.NewLive()
	}
	return q.Client
}

func diskPathError(summary, path string, cause error) error {
	reason := "filesystem error"
	code := diagnostic.CodeUnavailable
	if errors.Is(cause, os.ErrPermission) {
		reason, code = "permission denied", diagnostic.CodePermission
	}
	return &diagnostic.Error{Code: code, Summary: summary, Fields: []diagnostic.Field{{Label: "expected path", Value: path}, {Label: "reason", Value: reason}}, Hint: "verify ownership and permissions for the state directory", Cause: cause}
}

func diskToolError(summary, destination string, cause error) *diagnostic.Error {
	if errors.Is(cause, toolqemuimg.ErrNotInstalled) {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "machine disk tool is not installed", Fields: []diagnostic.Field{{Label: "required executable", Value: "qemu-img"}}, Hint: "install qemu-img and retry", Cause: cause}
	}
	return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: summary, Fields: []diagnostic.Field{{Label: "destination", Value: destination}, {Label: "disk tool", Value: "qemu-img"}}, Cause: cause}
}
