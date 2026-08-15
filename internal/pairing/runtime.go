package pairing

import (
	"context"

	"github.com/awrenn/vm/internal/domain"
)

type Runtime interface {
	Reconcile(context.Context, domain.StackPair) error
	Remove(context.Context, domain.StackPair) error
}
