package network

import (
	"context"
	"fmt"

	"github.com/awrenn/vm/internal/domain"
)

type Manager interface {
	Prepare(context.Context, domain.Machine) (domain.NetworkAttachment, error)
	Release(context.Context, domain.NetworkAttachment) error
	Destroy(context.Context, domain.Network) error
}

type ExportManager interface {
	Publish(context.Context, domain.Network, domain.NetworkExport) error
	Hide(context.Context, domain.Network, domain.NetworkExport) error
	Observe(context.Context, domain.Network, domain.NetworkExport) (domain.ExportRuntimeState, error)
}

type HostPrivilegeError struct {
	Network    string
	Operation  string
	Capability string
	Err        error
}

func (e *HostPrivilegeError) Error() string {
	return fmt.Sprintf("export network %q failed to %s: %v", e.Network, e.Operation, e.Err)
}

func (e *HostPrivilegeError) Unwrap() error { return e.Err }

func (e *HostPrivilegeError) RequiredCapability() string {
	if e.Capability == "" {
		return "CAP_NET_ADMIN"
	}
	return e.Capability
}
