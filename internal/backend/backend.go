package backend

import (
	"context"
	"io"

	"github.com/awrenn/vm/internal/domain"
)

type VM interface {
	Start(context.Context, domain.Machine, domain.NetworkAttachment, StartOptions) (*domain.Runtime, error)
	Stop(context.Context, domain.Machine) error
	Kill(context.Context, domain.Machine) error
	Freeze(context.Context, domain.Machine) error
	Unfreeze(context.Context, domain.Machine) error
}

type StartOptions struct {
	WaitForCloudInit bool
}

type PortPublisher interface {
	Publish(context.Context, domain.Machine, domain.PortPublication) error
	Unpublish(context.Context, domain.Machine, domain.PortPublication) error
}

type NetworkAttacher interface {
	AttachNetwork(context.Context, domain.Machine, domain.MachineNIC, domain.NICAttachment) (domain.RuntimeNIC, error)
}

type ConsoleOpener interface {
	OpenConsole(domain.Machine) (io.ReadCloser, error)
}
