// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/hex"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/nvidia-dev/vmctl/examples/nico-local-dpf/src/internal/installermedia"
)

func installerTemplate(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile("testdata/installer.efi.hex")
	if err != nil {
		t.Fatal(err)
	}
	efi, err := hex.DecodeString(strings.Join(strings.Fields(string(raw)), ""))
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	input, template := filepath.Join(root, "installer.efi"), filepath.Join(root, "template.img")
	if err := os.WriteFile(input, efi, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := installermedia.CreateTemplate(input, template); err != nil {
		t.Fatal(err)
	}
	return template
}

func TestFindProvisionRequestOnBootableMedium(t *testing.T) {
	template := installerTemplate(t)
	device := filepath.Join(t.TempDir(), "media.img")
	legacy, err := parseProvisionRequest(validPayload())
	if err != nil {
		t.Fatal(err)
	}
	want := installermedia.Request{Version: 1, ID: strings.Repeat("a", 32), BFBURL: legacy.bfbURL, BFCfg: string(legacy.bfCfg)}
	if err := installermedia.Prepare(template, device, want); err != nil {
		t.Fatal(err)
	}
	got, selectedDevice, found, err := findProvisionRequest(device)
	if err != nil || !found || selectedDevice != device || got.requestID != want.ID || got.bfbURL != want.BFBURL || string(got.bfCfg) != want.BFCfg {
		t.Fatalf("bootable provisioning media = %#v, %q, %t, %v", got, selectedDevice, found, err)
	}
}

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
	target := installerTemplate(t)
	request := provisionRequest{requestID: strings.Repeat("b", 32), bfbURL: "http://192.168.50.250:32662/bfb/nico.bfb"}
	if err := install(context.Background(), target, request, runner); err != nil {
		t.Fatal(err)
	}
	want := [][]string{
		{"qemu-img", "convert", "-p", "-f", "qcow2", "-O", "raw", "-S", "0", request.bfbURL, target},
		{"sync"},
		{"qemu-img", "compare", "-f", "qcow2", "-F", "raw", request.bfbURL, target},
		{"sgdisk", "-epv", target},
		{"partprobe", target},
		{"sync"},
		{"blockdev", "--flushbufs", target},
		{"systemctl", "reboot"},
	}
	if !reflect.DeepEqual(commands, want) {
		t.Fatalf("commands = %#v, want %#v", commands, want)
	}
	commands = nil
	if err := install(context.Background(), target, request, runner); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(commands, [][]string{{"systemctl", "reboot"}}) {
		t.Fatalf("completed installation replayed disk writes: %#v", commands)
	}
}
