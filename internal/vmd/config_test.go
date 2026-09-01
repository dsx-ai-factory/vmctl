// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package vmd

import (
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/nvidia-dev/vmctl/internal/logging"
	"github.com/nvidia-dev/vmctl/internal/vmdconfig"
)

func TestConfigurationSnapshotRoundTripsToWorker(t *testing.T) {
	config := vmdconfig.Default()
	config.DefaultImageRegistry = "registry.example.com"
	config.ImageValidationTimeout = 47 * time.Minute
	snapshot, err := newConfigurationSnapshot(config)
	if err != nil {
		t.Fatal(err)
	}
	environment, err := childEnvironment([]string{
		"PATH=/usr/bin",
		ChildEnvironment + "=untrusted",
		ConfigurationEnvironment + "=untrusted",
		logging.DescriptorEnvironment + "=99",
	}, "generation", snapshot)
	if err != nil {
		t.Fatal(err)
	}
	lookup := func(name string) (string, bool) {
		prefix := name + "="
		for _, entry := range environment {
			if strings.HasPrefix(entry, prefix) {
				return strings.TrimPrefix(entry, prefix), true
			}
		}
		return "", false
	}
	decoded, err := ConfigFromEnvironment(lookup)
	if err != nil {
		t.Fatal(err)
	}
	if decoded != config {
		t.Fatalf("worker configuration = %#v, want %#v", decoded, config)
	}
	for _, entry := range environment {
		if entry == logging.DescriptorEnvironment+"=99" {
			t.Fatal("untrusted daemon log descriptor was retained")
		}
	}
}

func TestAttachWorkerLogUsesNextExtraDescriptor(t *testing.T) {
	command := exec.Command("true")
	command.ExtraFiles = []*os.File{os.Stdin}
	attachWorkerLog(command, os.Stderr)
	if len(command.ExtraFiles) != 2 || command.ExtraFiles[1] != os.Stderr {
		t.Fatalf("worker extra files = %#v", command.ExtraFiles)
	}
	want := logging.DescriptorEnvironment + "=4"
	if len(command.Env) != 1 || command.Env[0] != want {
		t.Fatalf("worker environment = %#v, want %q", command.Env, want)
	}
}

func TestConfigFromEnvironmentRejectsMissingWorkerSnapshot(t *testing.T) {
	_, err := ConfigFromEnvironment(func(name string) (string, bool) {
		return map[string]string{ChildEnvironment: "1"}[name], name == ChildEnvironment
	})
	want := "vm daemon configuration snapshot is missing"
	if err == nil || err.Error() != want {
		t.Fatalf("ConfigFromEnvironment() error = %q, want %q", err, want)
	}
}

func TestValidateRequestRejectsInvalidConfiguration(t *testing.T) {
	request := request{
		Version: protocolVersion, Directory: t.TempDir(), StateDir: t.TempDir(),
		Configuration: configurationSnapshot{Version: configurationSnapshotVersion, Value: vmdconfig.VMDConfig{LogLevel: logging.LevelInfo}},
	}
	err := validateRequest(request)
	if err == nil || !strings.Contains(err.Error(), "setting: request_timeout") {
		t.Fatalf("validateRequest() error = %v, want invalid request timeout", err)
	}
}
