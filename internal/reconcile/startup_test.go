// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package reconcile

import (
	"context"
	"errors"
	"testing"
)

type startupRegistry struct {
	directories []string
	err         error
}

func (r startupRegistry) Directories() ([]string, error) { return r.directories, r.err }

func TestStartupServiceContinuesAcrossStateDirectoryFailures(t *testing.T) {
	cause := errors.New("state is unavailable")
	var opened []string
	service := StartupService{
		Registry: startupRegistry{directories: []string{"/state/a", "/state/b"}},
		Open: func(directory string) (StartupRuntime, error) {
			opened = append(opened, directory)
			if directory == "/state/a" {
				return StartupRuntime{}, cause
			}
			return StartupRuntime{Reconcile: func(context.Context) error { return nil }, Close: func() error { return nil }}, nil
		},
	}
	report, err := service.Reconcile(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(opened) != 2 || report.Directories != 2 || report.Reconciled != 1 || len(report.Warnings) != 1 || !errors.Is(report.Warnings[0], cause) {
		t.Fatalf("opened = %#v, report = %#v", opened, report)
	}
}

func TestStartupServiceReturnsRegistryFailure(t *testing.T) {
	cause := errors.New("registry is corrupt")
	service := StartupService{Registry: startupRegistry{err: cause}, Open: func(string) (StartupRuntime, error) { return StartupRuntime{}, nil }}
	_, err := service.Reconcile(t.Context())
	if !errors.Is(err, cause) {
		t.Fatalf("Reconcile() error = %v", err)
	}
}
