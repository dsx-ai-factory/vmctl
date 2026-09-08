// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func validPayload() []byte {
	return []byte(strings.Join([]string{
		provisioningMagic,
		bfbURLPrefix + "http://192.168.50.250:32662/bfb/nico.bfb",
		"",
		dpfHeader,
		"network:",
		"  config: disabled",
		"EOF",
		userHeader,
		"#cloud-config",
		"write_files: []",
		"EOF",
		"",
	}, "\n"))
}

func TestParseProvisionRequest(t *testing.T) {
	t.Parallel()
	request, err := parseProvisionRequest(validPayload())
	if err != nil {
		t.Fatal(err)
	}
	if request.bfbURL != "http://192.168.50.250:32662/bfb/nico.bfb" {
		t.Fatalf("BFB URL = %q", request.bfbURL)
	}
	if !strings.Contains(string(request.bfCfg), userHeader) {
		t.Fatal("bf.cfg was not preserved")
	}
}

func TestParseProvisionRequestRejectsInvalidPayload(t *testing.T) {
	t.Parallel()
	valid := string(validPayload())
	for name, payload := range map[string]string{
		"wrong magic":    strings.Replace(valid, provisioningMagic, "OTHER/1", 1),
		"wrong registry": strings.Replace(valid, dpfBFBRegistry, "evil.test", 1),
		"query":          strings.Replace(valid, "nico.bfb", "nico.bfb?other", 1),
		"nested image":   strings.Replace(valid, "nico.bfb", "nested/nico.bfb", 1),
		"missing config": strings.Replace(valid, userHeader, "other", 1),
		"embedded NUL":   valid + "\x00junk",
	} {
		name, payload := name, payload
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if _, err := parseProvisionRequest([]byte(payload)); err == nil {
				t.Fatal("parseProvisionRequest() succeeded; want rejection")
			}
		})
	}
}

func TestFindProvisionRequestIgnoresOtherMedia(t *testing.T) {
	t.Parallel()
	device := filepath.Join(t.TempDir(), "media.raw")
	if err := os.WriteFile(device, []byte("ordinary media\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _, found, err := findProvisionRequest(device)
	if err != nil {
		t.Fatal(err)
	}
	if found {
		t.Fatal("ordinary medium was selected")
	}
}

func TestInstallUsesRequestedBFBAndReboots(t *testing.T) {
	t.Parallel()
	var commands [][]string
	runner := func(_ context.Context, name string, arguments ...string) error {
		commands = append(commands, append([]string{name}, arguments...))
		return nil
	}
	request := provisionRequest{bfbURL: "http://192.168.50.250:32662/bfb/nico.bfb"}
	if err := install(context.Background(), "/dev/test", request, runner); err != nil {
		t.Fatal(err)
	}
	want := [][]string{
		{"qemu-img", "convert", "-p", "-f", "qcow2", "-O", "raw", "-S", "0", request.bfbURL, "/dev/test"},
		{"sync"},
		{"qemu-img", "compare", "-f", "qcow2", "-F", "raw", request.bfbURL, "/dev/test"},
		{"sgdisk", "-epv", "/dev/test"},
		{"partprobe", "/dev/test"},
		{"sync"},
		{"blockdev", "--flushbufs", "/dev/test"},
		{"systemctl", "reboot"},
	}
	if !reflect.DeepEqual(commands, want) {
		t.Fatalf("commands = %#v, want %#v", commands, want)
	}
}
