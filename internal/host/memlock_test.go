// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT
package host

import (
	"bytes"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"testing"
)

func TestSetupMemlockOptInAndPlan(t *testing.T) {
	for _, apply := range []bool{false, true} {
		root := t.TempDir()
		var out bytes.Buffer
		m, _ := testSetupManager(t, root, &out)
		m.LookupUserID = func(id string) (*user.User, error) { return &user.User{Uid: id, Username: "tester"}, nil }
		if err := m.setupMemlock(t.Context(), 1234, "", apply); err != nil {
			t.Fatal(err)
		}
		if out.Len() != 0 {
			t.Fatal("empty limit must do nothing")
		}
		if err := m.setupMemlock(t.Context(), 1234, "32G", apply); err != nil {
			t.Fatal(err)
		}
		files := map[string]string{
			"etc/systemd/system/user@1234.service.d/90-vm-memlock.conf": "# Managed by vm host setup.\n[Service]\nLimitMEMLOCK=32G\n",
			"etc/security/limits.d/90-vm-memlock-1234.conf":             "# Managed by vm host setup.\ntester - memlock 33554432\n",
			"etc/vm/memlock/1234": "32G\n",
		}
		for path, want := range files {
			data, err := os.ReadFile(filepath.Join(root, path))
			if !apply {
				if !os.IsNotExist(err) {
					t.Fatalf("preview wrote %s", path)
				}
				continue
			}
			if err != nil || string(data) != want {
				t.Fatalf("%s: %q, %v", path, data, err)
			}
		}
		if !strings.Contains(out.String(), "LimitMEMLOCK=32G") {
			t.Fatal(out.String())
		}
	}
}

func TestSetupRejectsMemlockBeforeMutation(t *testing.T) {
	var out bytes.Buffer
	m, _ := testSetupManager(t, t.TempDir(), &out)
	err := m.Setup(t.Context(), SetupOptions{Apply: true, SkipDeps: true, Memlock: "1G\nExecStart=/bin/false"})
	if err == nil || out.Len() != 0 {
		t.Fatalf("got %v, output %q", err, out.String())
	}
}
