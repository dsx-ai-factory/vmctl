// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package nativeqemu

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRuntimeFileDigestReuseIsLocalToOneVerification(t *testing.T) {
	id := strings.Repeat("a", 64)
	dir := runtimeFixture(t, t.TempDir(), id, "11.1.0")
	// Model an established installation without sleeping for a clock tick.
	ctx := verificationAt(t.Context(), time.Now().Add(time.Minute))
	_, manifest, err := ResolvePin(ctx, id, dir, id)
	if err != nil {
		t.Fatal(err)
	}
	const name = "bin/qemu-system-x86_64"
	info, err := os.Stat(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	recent := verificationAt(t.Context(), info.ModTime().Add(time.Second))
	if _, err := ValidateDirectory(recent, dir, id); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		ctx   context.Context
		reuse bool
	}{
		{"same launch", context.WithoutCancel(ctx), true},
		{"recent file in same launch", recent, false},
		{"next launch", WithVerification(ctx), false},
		{"outside launch", t.Context(), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, err := os.Open(filepath.Join(dir, name))
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := f.Close(); err != nil {
					t.Error(err)
				}
			}()
			digest, err := runtimeFileDigest(tc.ctx, f)
			if err != nil || digest != manifest.Files[name] {
				t.Fatalf("unexpected digest %q, error %v", digest, err)
			}
			// A cache hit never reads the executable's bytes.
			offset, err := f.Seek(0, io.SeekCurrent)
			if err != nil {
				t.Fatal(err)
			}
			if (offset == 0) != tc.reuse {
				t.Fatalf("file offset = %d, want digest reuse = %t", offset, tc.reuse)
			}
		})
	}
}
