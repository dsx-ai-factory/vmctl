// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package disk

import (
	"errors"
	"testing"

	"github.com/nvidia-dev/vmctl/internal/clients/qemuimg"
	qemuimgdry "github.com/nvidia-dev/vmctl/internal/clients/qemuimg/dryrun"
	"github.com/nvidia-dev/vmctl/internal/domain"
)

func TestCloneCreatesQCOW2Overlay(t *testing.T) {
	client := qemuimgdry.New()
	cloner := NewCloner(client)
	destination, err := cloner.Clone(t.Context(), domain.Image{Tag: "base", Format: "raw", DiskPath: "/images/base.raw"}, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	actions := client.Actions()
	want := qemuimg.OverlayRequest{BackingPath: "/images/base.raw", BackingFormat: "raw", Destination: destination, Format: "qcow2"}
	if len(actions) != 1 || actions[0].Overlay == nil || *actions[0].Overlay != want {
		t.Fatalf("actions = %#v, want overlay %#v", actions, want)
	}
}

func TestCloneMapsMissingToolDiagnostic(t *testing.T) {
	client := qemuimgdry.New()
	client.AddFault(qemuimgdry.Fault{Operation: qemuimg.OperationCreateOverlay, Err: qemuimg.ErrNotInstalled})
	_, err := NewCloner(client).Clone(t.Context(), domain.Image{Tag: "base", Format: "qcow2", DiskPath: "/images/base.qcow2"}, t.TempDir())
	const want = "machine disk tool is not installed\n  image: base\n  required executable: qemu-img\n  hint: install qemu-img and retry"
	if err == nil || err.Error() != want || !errors.Is(err, qemuimg.ErrNotInstalled) {
		t.Fatalf("clone error = %v, want %q", err, want)
	}
}

func TestCopyCreatesIndependentQCOW2(t *testing.T) {
	client := qemuimgdry.New()
	cloner := NewCloner(client)
	destination, err := cloner.Copy(t.Context(), "/machines/source.qcow2", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	actions := client.Actions()
	want := qemuimg.ConvertRequest{Source: "/machines/source.qcow2", Destination: destination, Format: "qcow2"}
	if len(actions) != 1 || actions[0].Convert == nil || *actions[0].Convert != want {
		t.Fatalf("actions = %#v, want conversion %#v", actions, want)
	}
}
