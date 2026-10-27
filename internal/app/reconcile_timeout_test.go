// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/vmdconfig"
)

func verificationTimeout(ctx context.Context) error {
	<-ctx.Done()
	return &diagnostic.Error{Code: diagnostic.CodeTimeout, Summary: "managed image artifact verification timed out", Fields: []diagnostic.Field{{Label: "image", Value: "lab"}}, Cause: ctx.Err()}
}

func TestReconcileNamesTheReconciliationSettingWhenVerificationTimesOut(t *testing.T) {
	config := vmdconfig.Default()
	config.ReconciliationTimeout = 5 * time.Millisecond
	want := "managed image artifact verification timed out\n  image: lab\n  configured timeout: 5ms\n  timeout setting: timeouts.reconciliation\n  hint: increase timeouts.reconciliation in .vm.cfg and retry"
	for name, run := range map[string]func() error{
		"all machines": func() error { return reconcileRuntimeState(t.Context(), verificationTimeout, config) },
		"one machine": func() error {
			return reconcileExactRuntimeState(t.Context(), func(ctx context.Context, _ string) error { return verificationTimeout(ctx) }, "node", config)
		},
	} {
		err := run()
		if err == nil || err.Error() != want || !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("%s: reconcile error = %v, want %q", name, err, want)
		}
	}
}
