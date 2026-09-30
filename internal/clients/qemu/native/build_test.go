// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package native

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/subprocess"
)

func TestQEMUVersionMatchesPinnedRecipes(t *testing.T) {
	for name, script := range map[string]string{"prepare.sh": prepareScript, "build.sh": buildScript} {
		if !strings.Contains(script, "qemu-"+QEMUVersion+".tar.xz") && !strings.Contains(script, "== "+QEMUVersion+" ]]") {
			t.Errorf("%s does not pin QEMU %s", name, QEMUVersion)
		}
	}
}

func TestBuildUsesEmbeddedSourcesAndCleansUpOnFailure(t *testing.T) {
	for _, fail := range []bool{false, true} {
		cause := errors.New("compiler failed")
		var sourceDir string
		builder := Builder{Run: func(_ context.Context, spec subprocess.Spec) error {
			if spec.Executable != "bash" || len(spec.Arguments) != 2 || spec.Arguments[1] != "/managed/prefix" || !reflect.DeepEqual(spec.Environment, []string{"DESTDIR=/staging"}) {
				t.Fatalf("build invocation = %#v", spec)
			}
			sourceDir = filepath.Dir(spec.Arguments[0])
			for _, name := range []string{"prepare.sh", "build.sh", "vmctl-pci.c"} {
				if data, err := os.ReadFile(filepath.Join(sourceDir, name)); err != nil || len(data) == 0 {
					t.Fatalf("embedded %s = %d bytes, %v", name, len(data), err)
				}
			}
			if fail {
				return cause
			}
			return nil
		}}
		err := builder.Build(t.Context(), "/managed/prefix", "/staging")
		if fail {
			want := "native QEMU could not be built\n  stage: compile and install frontend\n  system error: compiler failed"
			if !errors.Is(err, cause) || !diagnostic.IsCode(err, diagnostic.CodeUnavailable) || err.Error() != want {
				t.Fatalf("error = %v", err)
			}
		} else if err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(sourceDir); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("source directory remains: %v", err)
		}
	}
}

func TestVerifyBothGuestArchitecturesWithoutStartingGuests(t *testing.T) {
	var binaries []string
	builder := Builder{Output: func(ctx context.Context, spec subprocess.Spec) ([]byte, error) {
		if _, ok := ctx.Deadline(); !ok {
			t.Fatal("missing deadline")
		}
		if !reflect.DeepEqual(spec.Arguments, []string{"-machine", "none", "-device", "vmctl-pci,help"}) {
			t.Fatalf("probe = %#v", spec)
		}
		binaries = append(binaries, spec.Executable)
		return []byte("vmctl-pci options: library config bar0-size"), nil
	}}
	if err := builder.Verify(t.Context(), "/runtime"); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(binaries, []string{"/runtime/bin/qemu-system-x86_64", "/runtime/bin/qemu-system-aarch64"}) {
		t.Fatalf("binaries = %v", binaries)
	}
}

func TestVerifyRejectsMissingFrontendAndPreservesProbeFailure(t *testing.T) {
	builder := Builder{Output: func(context.Context, subprocess.Spec) ([]byte, error) { return []byte("stock QEMU"), nil }}
	err := builder.Verify(t.Context(), "/runtime")
	want := "native QEMU frontend is unavailable\n  executable: /runtime/bin/qemu-system-x86_64\n  hint: rerun 'sudo vm host setup --apply --native-devices'"
	if err == nil || err.Error() != want {
		t.Fatalf("error = %v", err)
	}
	builder.Output = func(context.Context, subprocess.Spec) ([]byte, error) { return nil, context.DeadlineExceeded }
	err = builder.Verify(t.Context(), "/runtime")
	if !errors.Is(err, context.DeadlineExceeded) || !diagnostic.IsCode(err, diagnostic.CodeTimeout) {
		t.Fatalf("timeout = %v", err)
	}
}
