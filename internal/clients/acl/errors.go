package acl

import (
	"errors"

	internalerrors "github.com/awrenn/vm/internal/errors"
)

var (
	ErrContextCanceled       = errors.New("ACL operation context canceled")
	ErrExecutableNotFound    = errors.New("ACL executable not found")
	ErrInvalidInstallation   = errors.New("ACL installation is invalid")
	ErrResourceExhausted     = internalerrors.ErrResourceExhausted
	ErrFailure               = internalerrors.ErrFailure
	ErrPermissionDenied      = internalerrors.ErrPermissionDenied
	ErrOperationNotSupported = internalerrors.ErrOperationNotSupported
	ErrInformational         = internalerrors.ErrInformational
	ErrLocalResource         = internalerrors.ErrLocalResource
	ErrRetry                 = internalerrors.ErrRetry
)
