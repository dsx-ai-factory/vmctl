// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package projectconfig

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nvidia-dev/vmctl/internal/logging"
)

func TestDiscoverUsesNearestAncestorAndResolvesRelativeStateDir(t *testing.T) {
	root := t.TempDir()
	child := filepath.Join(root, "services", "api")
	if err := os.MkdirAll(child, 0o755); err != nil {
		t.Fatal(err)
	}
	writeConfig(t, root, "state-dir: root-state\n")
	nearest := filepath.Join(root, "services")
	writeConfig(t, nearest, "state-dir: .state\n")

	config, err := Discover(child)
	if err != nil {
		t.Fatal(err)
	}
	if config.Path != filepath.Join(nearest, Filename) {
		t.Fatalf("path = %q, want nearest ancestor config", config.Path)
	}
	if want := filepath.Join(nearest, ".state"); config.StateDir != want {
		t.Fatalf("state dir = %q, want %q", config.StateDir, want)
	}
}

func TestLoadAppliesNamedDaemonTimeoutOverrides(t *testing.T) {
	path := filepath.Join("testdata", "default-registry", Filename)
	config, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if config.VMDConfig.ImageValidationTimeout != 47*time.Minute ||
		config.VMDConfig.RuntimeLaunchTimeout != 9*time.Minute ||
		config.VMDConfig.NetworkNamespaceStopTimeout != 19*time.Second ||
		config.VMDConfig.DatabaseLockTimeout != 17*time.Second ||
		config.VMDConfig.PowerRequestTimeout != 11*time.Minute {
		t.Fatalf("daemon configuration = %#v", config.VMDConfig)
	}
	if config.VMDConfig.ImagePushTimeout != 2*time.Hour {
		t.Fatalf("unconfigured image push timeout = %s, want compiled default", config.VMDConfig.ImagePushTimeout)
	}
	if config.VMDConfig.DefaultImageRegistry != "127.0.0.1:9" {
		t.Fatalf("default image registry = %q, want 127.0.0.1:9", config.VMDConfig.DefaultImageRegistry)
	}
}

func TestLoadAppliesDaemonLogLevel(t *testing.T) {
	path := filepath.Join(t.TempDir(), Filename)
	if err := os.WriteFile(path, []byte("log-level: debug\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	config, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if config.VMDConfig.LogLevel != logging.LevelDebug {
		t.Fatalf("daemon log level = %q, want debug", config.VMDConfig.LogLevel)
	}
}

func TestLoadRejectsUnsupportedDaemonLogLevel(t *testing.T) {
	path := filepath.Join(t.TempDir(), Filename)
	if err := os.WriteFile(path, []byte("log-level: trace\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Load(path)
	if err == nil || !strings.Contains(err.Error(), "log-level must be debug, info, warn, or error") {
		t.Fatalf("Load() error = %v", err)
	}
}

func TestLoadRejectsUnknownAndInvalidDaemonTimeouts(t *testing.T) {
	for name, testCase := range map[string]struct {
		contents string
		want     string
	}{
		"unknown": {"timeouts:\n  image-validaton: 1m\n", "timeouts.image-validaton is not supported"},
		"invalid": {"timeouts:\n  image-validation: eventually\n", "timeouts.image-validation must be a duration greater than zero"},
		"ceiling": {"timeouts:\n  action: 25h\n", "timeout settings are inconsistent"},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), Filename)
			if err := os.WriteFile(path, []byte(testCase.contents), 0o600); err != nil {
				t.Fatal(err)
			}
			_, err := Load(path)
			if err == nil || !strings.Contains(err.Error(), testCase.want) {
				t.Fatalf("Load() error = %v, want containing %q", err, testCase.want)
			}
		})
	}
}

func TestDiscoverWithoutConfigReturnsZeroValue(t *testing.T) {
	config, err := Discover(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if config != (Config{}) {
		t.Fatalf("config = %#v, want zero value", config)
	}
}

func TestLoadRejectsUnknownAndEmptyValues(t *testing.T) {
	for name, testCase := range map[string]struct {
		contents string
		want     string
	}{
		"unknown":          {"state-dir: .state\ntyop: true\n", `field "tyop" is not supported`},
		"empty":            {"state-dir: \"\"\n", "state-dir must not be empty"},
		"empty registry":   {"default-registry: \"\"\n", "default-registry must not be empty"},
		"invalid registry": {"default-registry: https://registry.example.com/team\n", "default-registry must be an explicit registry host"},
		"document":         {"state-dir: .state\n---\nstate-dir: other\n", "multiple YAML documents"},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), Filename)
			if err := os.WriteFile(path, []byte(testCase.contents), 0o600); err != nil {
				t.Fatal(err)
			}
			_, err := Load(path)
			if err == nil || !strings.Contains(err.Error(), testCase.want) {
				t.Fatalf("error = %v, want containing %q", err, testCase.want)
			}
		})
	}
}

func writeConfig(t *testing.T, dir, contents string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, Filename), []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
}
