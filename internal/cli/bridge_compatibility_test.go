// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NVIDIA/vmctl/internal/vmdconfig"
)

// A legacy state directory can have keys this version cannot parse. The
// matching power client owns config discovery. The listener must not open
// the host's state itself or send its new command to an old daemon.
func TestBridgeClientLegacyConfiguration(t *testing.T) {
	dir := t.TempDir()
	legacy := filepath.Join(dir, ".vm.cfg")
	before := []byte("artifact-registry: example.invalid\nartifact-publish: false\n")
	if err := os.WriteFile(legacy, before, 0600); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name string
		args []string
		want string
	}{
		{"explicit state", []string{"--state-dir", dir}, "EquipmentBridge power client cannot be opened"},
		{"missing state", nil, "--state-dir is required"},
	} {
		t.Run(test.name, func(t *testing.T) {
			var out, stderr bytes.Buffer
			c := New(&out, &stderr)
			c.executionMode = executionClient
			c.daemonDispatch = func(context.Context, []string, string, vmdconfig.VMDConfig) (int, error) {
				t.Fatal("listener dispatched to incompatible daemon")
				return 1, nil
			}
			args := append(test.args, "machine", "equipment-bridge", "--socket", filepath.Join(dir, "test.sock"), "--power-client", filepath.Join(dir, "not-installed"), "sample")
			code := c.Run(t.Context(), args)
			if code == 0 || !strings.Contains(stderr.String(), test.want) {
				t.Fatalf("exit %d: %s", code, stderr.String())
			}
		})
	}
	if after, err := os.ReadFile(legacy); err != nil || !bytes.Equal(before, after) {
		t.Fatalf("changed host config: %v", err)
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 1 {
		t.Fatalf("unexpected state initialization: %v, %v", files, err)
	}
}
