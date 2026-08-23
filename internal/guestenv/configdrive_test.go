// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package guestenv

import (
	"errors"
	"io"
	"os"
	"strings"
	"testing"

	filebackend "github.com/diskfs/go-diskfs/backend/file"
	"github.com/diskfs/go-diskfs/filesystem/fat12"
)

func TestRenderEnvironmentIsSortedAndShellQuoted(t *testing.T) {
	values := map[string]string{"Z_LAST": "$HOME", "A_FIRST": "it's ready", "EMPTY": ""}
	got, err := RenderEnvironment(values)
	if err != nil {
		t.Fatal(err)
	}
	want := "A_FIRST='it'\\''s ready'\nEMPTY=''\nZ_LAST='$HOME'\n"
	if got != want {
		t.Fatalf("environment = %q, want %q", got, want)
	}
}

func TestValidateRejectsUnsafeEnvironment(t *testing.T) {
	for name, values := range map[string]map[string]string{
		"empty name":  {"": "value"},
		"digit":       {"1PORT": "53"},
		"punctuation": {"NOT-VALID": "value"},
		"newline":     {"VALUE": "one\ntwo"},
		"nul":         {"VALUE": "one\x00two"},
	} {
		t.Run(name, func(t *testing.T) {
			if err := Validate(values); err == nil {
				t.Fatal("Validate succeeded, want error")
			}
		})
	}
}

func TestValidateRejectsOversizedEnvironment(t *testing.T) {
	values := map[string]string{"VALUE": strings.Repeat("x", maxEncodedSize)}
	if err := Validate(values); err == nil {
		t.Fatal("Validate accepted oversized environment")
	}
}

func TestRenderUserDataWritesEnvironmentBeforeHook(t *testing.T) {
	got, err := RenderUserData(map[string]string{"DHCP_CIDR": "10.0.0.0/8"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"path: /etc/vm/environment", "permissions: '0600'",
		"DHCP_CIDR='10.0.0.0/8'", "exec /usr/local/libexec/vm-first-boot",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("user-data missing %q:\n%s", want, got)
		}
	}
	if strings.Index(got, "DHCP_CIDR") > strings.Index(got, "runcmd:") {
		t.Fatal("environment is rendered after the first-boot hook")
	}
}

func TestCreateConfigDrive(t *testing.T) {
	path, err := CreateConfigDrive(t.Context(), t.TempDir(), "machine-id", map[string]string{"DHCP_CIDR": "10.0.0.0/8"})
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() != configDriveSize || info.Mode().Perm() != 0o600 {
		t.Fatalf("config drive size/mode = %d/%o", info.Size(), info.Mode().Perm())
	}
	storage, err := filebackend.OpenFromPath(path, true)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := storage.Close(); err != nil {
			t.Error(err)
		}
	}()
	fs, err := fat12.Read(storage, configDriveSize, 0, 512)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(fs.Label()); got != "CIDATA" {
		t.Fatalf("config drive label = %q", got)
	}
	for name, want := range map[string]string{
		"/meta-data": "instance-id: vm-machine-id",
		"/user-data": "DHCP_CIDR='10.0.0.0/8'",
	} {
		file, openErr := fs.OpenFile(name, os.O_RDONLY)
		if openErr != nil {
			t.Fatalf("open %s: %v", name, openErr)
		}
		content, readErr := io.ReadAll(file)
		closeErr := file.Close()
		if err := errors.Join(readErr, closeErr); err != nil || !strings.Contains(string(content), want) {
			t.Fatalf("%s = %q, %v", name, content, err)
		}
	}
}
