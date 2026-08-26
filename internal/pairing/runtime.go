// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pairing

import (
	"context"

	"github.com/nvidia-dev/vmctl/internal/domain"
)

type Runtime interface {
	Reconcile(context.Context, domain.NetworkPair) error
	Remove(context.Context, domain.NetworkPair) error
	ObservePair(context.Context, domain.NetworkPair) (domain.PairObservation, error)
}
