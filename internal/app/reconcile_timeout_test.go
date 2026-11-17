// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package app

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/NVIDIA/vmctl/internal/diagnostic"
	"github.com/NVIDIA/vmctl/internal/logging"
	"github.com/NVIDIA/vmctl/internal/vmdconfig"
)

func verificationTimeout(ctx context.Context) error {
	<-ctx.Done()
	return &diagnostic.Error{Code: diagnostic.CodeTimeout, Summary: "managed image artifact verification timed out", Fields: []diagnostic.Field{{Label: "image", Value: "lab"}}, Cause: ctx.Err()}
}

func TestReconcileNamesTheReconciliationSettingWhenVerificationTimesOut(t *testing.T) {
	config := vmdconfig.Default()
	config.ReconciliationTimeout = 5 * time.Millisecond
	want := "managed image artifact verification timed out\n  image: lab\n  configured timeout: 5ms\n  timeout setting: timeouts.reconciliation\n  hint: increase timeouts.reconciliation in .vm.cfg and retry"
	var output bytes.Buffer
	logger, err := logging.New(&output, logging.LevelWarn)
	if err != nil {
		t.Fatal(err)
	}
	ctx := logging.WithLogger(t.Context(), logger)
	for name, run := range map[string]func() error{
		"all machines": func() error { return reconcileRuntimeState(ctx, verificationTimeout, config) },
		"one machine": func() error {
			return reconcileExactRuntimeState(ctx, func(ctx context.Context, _ string) error { return verificationTimeout(ctx) }, "node", config)
		},
	} {
		output.Reset()
		if err := run(); err != nil {
			t.Fatalf("%s: reconciliation blocked command: %v", name, err)
		}
		// slog quotes multiline diagnostics in the warning record.
		for _, line := range strings.Split(want, "\n") {
			if !strings.Contains(output.String(), strings.TrimSpace(line)) {
				t.Errorf("%s: warning = %s, missing %q", name, &output, line)
			}
		}
	}
}

func TestReconciliationWarningPreservesDiagnosticAndHidesSensitiveCause(t *testing.T) {
	var output bytes.Buffer
	logger, err := logging.New(&output, logging.LevelWarn)
	if err != nil {
		t.Fatal(err)
	}
	ctx := logging.WithLogger(t.Context(), logger)
	failure := &diagnostic.Error{
		Code: diagnostic.CodeUnavailable, Summary: "runtime observation unavailable",
		Fields: []diagnostic.Field{{Label: "machine", Value: "node"}},
		Cause:  errors.New("credential=do-not-render"), CauseSensitive: true,
	}
	if err := reconcileRuntimeState(ctx, func(context.Context) error { return failure }); err != nil {
		t.Fatal(err)
	}
	warning := output.String()
	if !strings.Contains(warning, "runtime observation unavailable") || !strings.Contains(warning, "machine: node") || strings.Contains(warning, "do-not-render") {
		t.Fatalf("warning = %q", warning)
	}
}
