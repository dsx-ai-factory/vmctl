package pairing

import (
	"context"

	"github.com/awrenn/vm/internal/domain"
)

type Runtime interface {
	Reconcile(context.Context, domain.NetworkPair) error
	Remove(context.Context, domain.NetworkPair) error
	ObservePair(context.Context, domain.NetworkPair) (domain.PairObservation, error)
}
