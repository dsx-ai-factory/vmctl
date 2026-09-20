// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nvidia-dev/vmctl/examples/nico-local-dpf/src/internal/installermedia"
)

func TestExtractBFCfgFromBootableMedium(t *testing.T) {
	raw, err := os.ReadFile("testdata/installer.efi.hex")
	if err != nil {
		t.Fatal(err)
	}
	efi, err := hex.DecodeString(strings.Join(strings.Fields(string(raw)), ""))
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	input, template, device := filepath.Join(root, "installer.efi"), filepath.Join(root, "template.img"), filepath.Join(root, "media.img")
	if err := os.WriteFile(input, efi, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := installermedia.CreateTemplate(input, template); err != nil {
		t.Fatal(err)
	}
	request := installermedia.Request{Version: 1, ID: strings.Repeat("a", 32), BFBURL: "http://192.168.50.250:30085/bfb/nico.bfb",
		BFCfg: dpfHeader + "\nnetwork:\n  config: disabled\nEOF\n" + userHeader + "\n#cloud-config\nwrite_files: []\nEOF\n"}
	if err := installermedia.Prepare(template, device, request); err != nil {
		t.Fatal(err)
	}
	got, err := extractBFCfg(device)
	if err != nil {
		t.Fatal(err)
	}
	if string(got.dpf) != "network:\n  config: disabled\n" || string(got.userdata) != "#cloud-config\nwrite_files: []\n" {
		t.Fatal("bootable medium did not preserve DPF configuration")
	}
	repeated, err := extractBFCfg(device)
	if err != nil || string(repeated.metadata) != string(got.metadata) {
		t.Fatalf("same operation changed cloud-init identity: %v", err)
	}
	request.ID = strings.Repeat("b", 32)
	secondDevice := filepath.Join(root, "reinstall.img")
	if err := installermedia.Prepare(template, secondDevice, request); err != nil {
		t.Fatal(err)
	}
	reinstall, err := extractBFCfg(secondDevice)
	if err != nil || string(reinstall.metadata) == string(got.metadata) {
		t.Fatalf("new operation did not change cloud-init identity: %v", err)
	}
}

func TestExtractBFCfgAndInstallIdempotently(t *testing.T) {
	raw := strings.Join([]string{
		"UPDATE_DPU_OS=yes",
		dpfHeader,
		"network:",
		"  config: disabled",
		"EOF",
		userHeader,
		"#cloud-config",
		"write_files:",
		"  - path: /opt/dpf/config",
		"    content: dpf",
		"runcmd:",
		"  - [/opt/dpf/install-agent]",
		"EOF",
		"",
	}, "\n")
	device := filepath.Join(t.TempDir(), "config.raw")
	if err := os.WriteFile(device, append([]byte(raw), make([]byte, 512)...), 0o600); err != nil {
		t.Fatal(err)
	}
	vmUserdata := filepath.Join(t.TempDir(), "user-data")
	if err := os.WriteFile(vmUserdata, []byte(strings.Join([]string{
		"#cloud-config",
		"write_files:",
		"  - path: /etc/vm/environment",
		"    permissions: '0600'",
		"    content: DPU_CONTROL_MODE='dpf'",
		"runcmd:",
		"  - [sh, -c, /usr/local/libexec/vm-first-boot]",
		"",
	}, "\n")), 0o600); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	cleaned := 0
	cfg := config{
		mediaDevice: device, runtimeRoot: t.TempDir(), targetRoot: root,
		cloudInit: "unused", vmUserdata: vmUserdata,
	}
	clean := func() error { cleaned++; return nil }
	if err := run(cfg, clean); err != nil {
		t.Fatal(err)
	}
	if err := run(cfg, clean); err != nil {
		t.Fatal(err)
	}
	if cleaned != 1 {
		t.Fatalf("cloud-init clean count = %d, want 1", cleaned)
	}
	data, err := os.ReadFile(filepath.Join(root, "var/lib/cloud/seed/nocloud-net/user-data"))
	if err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{
		"path: /opt/dpf/config",
		"path: /etc/vm/environment",
		"/usr/local/libexec/vm-first-boot",
		"/opt/dpf/install-agent",
	} {
		if !strings.Contains(string(data), expected) {
			t.Fatalf("merged user-data does not contain %q:\n%s", expected, data)
		}
	}
	firstBoot := strings.Index(string(data), "/usr/local/libexec/vm-first-boot")
	installAgent := strings.Index(string(data), "/opt/dpf/install-agent")
	if firstBoot < 0 || installAgent < 0 || firstBoot >= installAgent {
		t.Fatalf("VM first boot must precede DPF agent installation:\n%s", data)
	}
}

func TestFirmwareMediaRejectsDuplicatePayload(t *testing.T) {
	raw := dpfHeader + "\nnetwork:\n  config: disabled\nEOF\n" +
		dpfHeader + "\nnetwork:\n  config: disabled\nEOF\n" +
		userHeader + "\n#cloud-config\nEOF\n"
	device := filepath.Join(t.TempDir(), "config.raw")
	if err := os.WriteFile(device, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := extractBFCfg(device)
	if err == nil || !strings.Contains(err.Error(), "duplicated") {
		t.Fatalf("error = %v", err)
	}
}

func TestFirmwareMediaIgnoresUnrelatedMedium(t *testing.T) {
	device := filepath.Join(t.TempDir(), "config.raw")
	if err := os.WriteFile(device, []byte("ordinary config drive\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := config{mediaDevice: device, targetRoot: t.TempDir(), cloudInit: "unused"}
	if err := run(cfg, func() error { t.Fatal("cloud-init was reset"); return nil }); err != nil {
		t.Fatal(err)
	}
}
