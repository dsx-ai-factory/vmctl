// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package vmd

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/NVIDIA/vmctl/internal/diagnostic"
	"github.com/NVIDIA/vmctl/internal/logging"
	"github.com/NVIDIA/vmctl/internal/vmdconfig"
)

func TestConfigurationSnapshotRoundTripsInRequest(t *testing.T) {
	config := vmdconfig.Default()
	config.VMMBuildID = strings.Repeat("a", 64)
	config.DefaultImageRegistry = "registry.example.com"
	config.ImageValidationTimeout = 47 * time.Minute
	config.ReconciliationInterval = 2 * time.Minute
	config.SnapshotCaptureWorkers = 3
	config.SnapshotMigrationBandwidthMiB = 512
	config.Compression.Level = "better"
	config.Compression.Workers = 2
	config.Compression.ParallelBlocks = false
	snapshot, err := newConfigurationSnapshot(config)
	if err != nil {
		t.Fatal(err)
	}
	payload, err := encodeConfigurationSnapshot(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	var decoded configurationSnapshot
	if err := json.Unmarshal([]byte(payload), &decoded); err != nil {
		t.Fatal(err)
	}
	if err := decoded.validate(); err != nil {
		t.Fatal(err)
	}
	if decoded.Version != 8 || decoded.Value != config {
		t.Fatalf("request configuration = %#v, want version 8 with %#v", decoded, config)
	}
}

func TestValidateRequestRejectsPreviousConfigurationVersions(t *testing.T) {
	for _, version := range []int{5, 6, 7} {
		err := validateRequest(request{
			Version: protocolVersion, Directory: t.TempDir(), StateDir: t.TempDir(),
			Configuration: configurationSnapshot{Version: version, Value: vmdconfig.Default()},
		})
		want := "vm daemon configuration version does not match\n  received version: " + strconv.Itoa(version) +
			"\n  expected version: 8\n  hint: restart vm-daemon.service so it uses the same vm executable"
		if !diagnostic.IsCode(err, diagnostic.CodeConflict) || err.Error() != want {
			t.Fatalf("validateRequest() error = %v, want %s", err, want)
		}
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
