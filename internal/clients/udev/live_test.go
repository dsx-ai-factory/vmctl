// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package udev

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/nvidia-dev/vmctl/internal/subprocess"
)

type recordingRunner struct {
	spec subprocess.Spec
	err  error
}

func (r *recordingRunner) Run(_ context.Context, spec subprocess.Spec) error {
	r.spec = spec
	return r.err
}
func TestLiveReloadsRules(t *testing.T) {
	runner := &recordingRunner{}
	if err := (&Live{runner: runner}).ReloadRules(t.Context()); err != nil {
		t.Fatal(err)
	}
	if runner.spec.Executable != "udevadm" || !reflect.DeepEqual(runner.spec.Arguments, []string{"control", "--reload-rules"}) {
		t.Fatalf("spec = %#v", runner.spec)
	}
}
func TestLiveReturnsTypedError(t *testing.T) {
	cause := errors.New("denied")
	err := (&Live{runner: &recordingRunner{err: cause}}).ReloadRules(t.Context())
	var typed *Error
	if !errors.As(err, &typed) || typed.Operation != OperationReloadRules || !errors.Is(err, cause) {
		t.Fatalf("error = %v, typed = %#v", err, typed)
	}
}
