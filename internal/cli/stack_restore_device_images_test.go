// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES.
// SPDX-License-Identifier: MIT
package cli

import (
	"bytes"
	"context"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NVIDIA/vmctl/internal/app"
)

func TestStackRestoreDeviceImagesDispatch(t *testing.T) {
	for _, protected := range []bool{false, true} {
		t.Run(map[bool]string{false: "plaintext", true: "protected"}[protected], func(t *testing.T) {
			dir := t.TempDir()
			metadata := `{"version":1}`
			if protected {
				metadata = `{"version":1,"protection":{"format":"tar+zstd+age-v1","payload":{"path":"snapshot.tar.zst.age","size":1,"sha256":"` + strings.Repeat("a", 64) + `"}}}`
			}
			if err := os.WriteFile(filepath.Join(dir, "bundle.json"), []byte(metadata), 0600); err != nil {
				t.Fatal(err)
			}
			var out, errout bytes.Buffer
			called := false
			command := NewWithRuntimeFactory(&out, &errout, func(_ context.Context, scope app.Scope) (app.Runtime, error) {
				return app.Runtime{StateDir: scope.StateDir, Stacks: app.StackService{RestoreWithDeviceImages: func(_ context.Context, path, password string, images map[string]string) error {
					called = true
					wantPassword := ""
					if protected {
						wantPassword = "test-password"
					}
					if path != dir || password != wantPassword || !maps.Equal(images, map[string]string{"cluster/nic": "localhost/nic:fixed", "cluster/other": "localhost/other:fixed"}) {
						t.Fatal("incorrect restore arguments")
					}
					return nil
				}}, Close: func() error { return nil }}, nil
			})
			command.environment = []string{snapshotPasswordVariable + "=test-password"}
			args := []string{"--state-dir", t.TempDir(), "stack", "restore", dir, "--device-image", "cluster/nic=localhost/nic:fixed", "--device-image", "cluster/other=localhost/other:fixed"}
			if code := command.Run(t.Context(), args); code != 0 || !called {
				t.Fatalf("code=%d called=%v: %s", code, called, errout.String())
			}
		})
	}
}

func TestStackRestoreRejectsInvalidDeviceImageFlags(t *testing.T) {
	for _, flags := range [][]string{{"--device-image", "missing-reference"}, {"--device-image", "=empty-name"}, {"--device-image", "cluster/nic="}, {"--device-image", "cluster/nic=one", "--device-image", "cluster/nic=two"}} {
		var out, errout bytes.Buffer
		called := false
		command := NewWithRuntimeFactory(&out, &errout, func(_ context.Context, scope app.Scope) (app.Runtime, error) {
			return app.Runtime{StateDir: scope.StateDir, Stacks: app.StackService{RestoreWithDeviceImages: func(context.Context, string, string, map[string]string) error { called = true; return nil }}, Close: func() error { return nil }}, nil
		})
		args := append([]string{"--state-dir", t.TempDir(), "stack", "restore", filepath.Join(t.TempDir(), "bundle")}, flags...)
		if code := command.Run(t.Context(), args); code == 0 || called {
			t.Fatalf("invalid flags accepted: code=%d called=%v", code, called)
		}
	}
}
