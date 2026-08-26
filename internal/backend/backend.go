// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package backend

import (
	"context"
	"io"

	"github.com/nvidia-dev/vmctl/internal/domain"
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

// PortPublicationObserver reports the applied runtime state of one exact
// publication. Services use it to resolve an ambiguous publish or unpublish
// result before compensating or retrying a mutation.
type PortPublicationObserver interface {
	PublicationPresent(context.Context, domain.Machine, domain.PortPublication) (bool, error)
}

type NetworkAttacher interface {
	AttachNetwork(context.Context, domain.Machine, domain.MachineNIC, domain.NICAttachment) (domain.RuntimeNIC, error)
}

type ConsoleOpener interface {
	OpenConsole(domain.Machine) (io.ReadCloser, error)
}
