package pairing

import (
	"context"
	"time"

	"github.com/awrenn/vm/internal/diagnostic"
	"github.com/awrenn/vm/internal/domain"
)

const (
	defaultPairReconcileTimeout = 30 * time.Second
	defaultPairObserveTimeout   = 5 * time.Second
)

type PairStatus struct {
	Configuration domain.NetworkPair     `json:"configuration"`
	Runtime       domain.PairObservation `json:"runtime"`
}

func (s PairingService) List(ctx context.Context) ([]PairStatus, error) {
	if err := s.validateObservationStore(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	pairs, err := s.Store.ListNetworkPairs()
	if err != nil {
		return nil, err
	}
	statuses := make([]PairStatus, 0, len(pairs))
	for _, pair := range pairs {
		status, err := s.Observe(ctx, pair)
		if err != nil {
			return nil, err
		}
		statuses = append(statuses, status)
	}
	return statuses, nil
}

func (s PairingService) Inspect(ctx context.Context, target string) (PairStatus, error) {
	if err := s.validateObservationStore(); err != nil {
		return PairStatus{}, err
	}
	if target == "" {
		return PairStatus{}, invalidObservation("network pair inspection target is empty")
	}
	if err := ctx.Err(); err != nil {
		return PairStatus{}, err
	}
	pair, err := s.Store.NetworkPair(target)
	if err != nil {
		return PairStatus{}, err
	}
	return s.Observe(ctx, pair)
}

func (s PairingService) Observe(ctx context.Context, pair domain.NetworkPair) (PairStatus, error) {
	if pair.ID == "" {
		return PairStatus{}, invalidObservation("network pair identity is empty")
	}
	if err := ctx.Err(); err != nil {
		return PairStatus{}, err
	}
	if s.Runtime == nil {
		return PairStatus{Configuration: pair, Runtime: domain.PairObservation{
			Runtime: domain.PairRuntimeUnknown, Detail: "pair runtime is unavailable", ObservedAt: s.now(),
		}}, nil
	}
	observeContext, cancel := pairContext(ctx, s.ObserveTimeout, defaultPairObserveTimeout)
	defer cancel()
	return PairStatus{Configuration: pair, Runtime: s.Runtime.ObservePair(observeContext, pair)}, nil
}

func (s PairingService) Reconcile(ctx context.Context, target string) (PairStatus, error) {
	if err := ctx.Err(); err != nil {
		return PairStatus{}, err
	}
	plan, err := s.PlanReconcile(target)
	if err != nil {
		return PairStatus{}, err
	}
	reconcileContext, cancel := pairContext(ctx, s.ReconcileTimeout, defaultPairReconcileTimeout)
	pair, err := s.ApplyReconcile(reconcileContext, plan)
	cancel()
	if err != nil {
		return PairStatus{}, err
	}
	return s.Observe(ctx, pair)
}

func (s PairingService) validateObservationStore() error {
	if s.Store == nil {
		return invalidObservation("network pair store is unavailable")
	}
	return nil
}

func pairContext(ctx context.Context, timeout, fallback time.Duration) (context.Context, context.CancelFunc) {
	if timeout == 0 {
		timeout = fallback
	}
	if timeout < 0 {
		return context.WithCancel(ctx)
	}
	return context.WithTimeout(ctx, timeout)
}

func invalidObservation(problem string) error {
	return &diagnostic.Error{
		Code: diagnostic.CodeInternal, Summary: "network pair observation service is unavailable",
		Fields: []diagnostic.Field{{Label: "problem", Value: problem}},
	}
}
