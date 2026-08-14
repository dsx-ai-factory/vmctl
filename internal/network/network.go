package network

import (
	"context"

	"github.com/awrenn/vm/internal/domain"
)

type Manager interface {
	Prepare(context.Context, domain.Machine) ([]domain.NetworkAttachment, error)
	Release(context.Context, []domain.NetworkAttachment) error
	Destroy(context.Context, domain.Network) error
}
