// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package acl

import (
	"errors"

	internalerrors "github.com/nvidia-dev/vmctl/internal/errors"
)

var (
	ErrContextCanceled       = errors.New("ACL operation context canceled")
	ErrExecutableNotFound    = errors.New("ACL executable not found")
	ErrInvalidInstallation   = errors.New("ACL installation is invalid")
	ErrResourceExhausted     = internalerrors.ErrResourceExhausted
	ErrFailure               = internalerrors.ErrFailure
	ErrPermissionDenied      = internalerrors.ErrPermissionDenied
	ErrOperationNotSupported = internalerrors.ErrOperationNotSupported
	ErrVerificationFailed    = errors.New("ACL verification failed")
	ErrInformational         = internalerrors.ErrInformational
	ErrLocalResource         = internalerrors.ErrLocalResource
	ErrRetry                 = internalerrors.ErrRetry
)
