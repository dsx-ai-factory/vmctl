// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package projectconfig

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/NVIDIA/vmctl/internal/diagnostic"
	"github.com/NVIDIA/vmctl/internal/logging"
	"github.com/NVIDIA/vmctl/internal/machineview"
)

func TestLoadReconciliationInterval(t *testing.T) {
	for name, test := range map[string]struct {
		contents string
		want     time.Duration
	}{
		"default":                       {"log-level: info\n", 30 * time.Second},
		"empty block":                   {"reconciliation: {}\n", 30 * time.Second},
		"configured":                    {"reconciliation:\n  interval: 2m\n", 2 * time.Minute},
		"fractional":                    {"reconciliation:\n  interval: 750ms\n", 750 * time.Millisecond},
		"independent of action timeout": {"reconciliation:\n  interval: 48h\n", 48 * time.Hour},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), Filename)
			if err := os.WriteFile(path, []byte(test.contents), 0600); err != nil {
				t.Fatal(err)
			}
			config, err := Load(path)
			if err != nil {
				t.Fatal(err)
			}
			if got := config.VMDConfig.ReconciliationInterval; got != test.want {
				t.Fatalf("reconciliation interval = %s, want %s", got, test.want)
			}
			if got := config.VMDConfig.ReconciliationTimeout; got != 30*time.Second {
				t.Fatalf("reconciliation timeout = %s, want unchanged default", got)
			}
		})
	}
}

func TestLoadRejectsInvalidReconciliationInterval(t *testing.T) {
	for _, value := range []string{"0s", "-1s", "eventually", "999999999999999999h", "\"\"", "null"} {
		t.Run(value, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), Filename)
			if err := os.WriteFile(path, []byte("reconciliation:\n  interval: "+value+"\n"), 0600); err != nil {
				t.Fatal(err)
			}
			_, err := Load(path)
			received := value
			if value == "\"\"" || value == "null" {
				received = ""
			}
			want := "project reconciliation interval is invalid\n  source: " + path + "\n  setting: reconciliation.interval\n  received interval: " + fmt.Sprintf("%q", received) + "\n  expected: a duration greater than zero, such as 30s or 2m"
			switch value {
			case "eventually", "999999999999999999h":
				want += "\n  system error: time: invalid duration \"" + value + "\""
			case "\"\"", "null":
				want += "\n  system error: time: invalid duration \"\""
			}
			if !diagnostic.IsCode(err, diagnostic.CodeInvalidInput) || err.Error() != want {
				t.Fatalf("Load() error = %v, want %s", err, want)
			}
		})
	}
}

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

func TestLoadAppliesMachineListColumns(t *testing.T) {
	path := filepath.Join(t.TempDir(), Filename)
	if err := os.WriteFile(path, []byte("output:\n  ps:\n    columns: [name, status, disk-used, disk-capacity]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	config, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	want := []machineview.Column{machineview.ColumnName, machineview.ColumnStatus, machineview.ColumnDiskUsed, machineview.ColumnDiskCapacity}
	if config.Output == nil || !reflect.DeepEqual(config.Output.PSColumns, want) {
		t.Fatalf("output configuration = %#v, want columns %#v", config.Output, want)
	}
}

func TestLoadRejectsInvalidMachineListColumns(t *testing.T) {
	for name, testCase := range map[string]struct {
		columns string
		want    string
	}{
		"empty":     {columns: "[]", want: "output.ps.columns at least one column is required"},
		"unknown":   {columns: "[name, size]", want: `output.ps.columns column "size" is not supported`},
		"duplicate": {columns: "[name, name]", want: `output.ps.columns column "name" is duplicated`},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), Filename)
			contents := "output:\n  ps:\n    columns: " + testCase.columns + "\n"
			if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
				t.Fatal(err)
			}
			_, err := Load(path)
			if err == nil || !strings.Contains(err.Error(), testCase.want) {
				t.Fatalf("Load() error = %v, want containing %q", err, testCase.want)
			}
		})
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

func TestLoadEnablesStrictHostKeyCheckingOnlyWhenConfigured(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		want       bool
	}{
		{name: "unset", body: "log-level: info\n", want: false},
		{name: "true", body: "ssh:\n  strict-host-key-checking: true\n", want: true},
		{name: "false", body: "ssh:\n  strict-host-key-checking: false\n", want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeConfig(t, dir, tc.body)
			config, err := Load(filepath.Join(dir, Filename))
			if err != nil {
				t.Fatal(err)
			}
			if config.VMDConfig.StrictHostKeyChecking != tc.want {
				t.Fatalf("StrictHostKeyChecking = %v, want %v", config.VMDConfig.StrictHostKeyChecking, tc.want)
			}
		})
	}
}

func TestLoadRejectsInvalidSSHSettings(t *testing.T) {
	for _, body := range []string{"ssh:\n  strict-host-key-checking: maybe\n", "ssh:\n  known-hosts: /tmp/known_hosts\n"} {
		dir := t.TempDir()
		writeConfig(t, dir, body)
		if _, err := Load(filepath.Join(dir, Filename)); err == nil || !strings.Contains(err.Error(), "project configuration is invalid") {
			t.Fatalf("Load(%q) error = %v", body, err)
		}
	}
}

func TestNearestConfigDecidesStrictHostKeyChecking(t *testing.T) {
	root := t.TempDir()
	child := filepath.Join(root, "project")
	if err := os.MkdirAll(child, 0o755); err != nil {
		t.Fatal(err)
	}
	writeConfig(t, root, "ssh:\n  strict-host-key-checking: true\n")
	writeConfig(t, child, "ssh:\n  strict-host-key-checking: false\n")
	config, err := Discover(child)
	if err != nil {
		t.Fatal(err)
	}
	if config.VMDConfig.StrictHostKeyChecking {
		t.Fatal("nearest .vm.cfg disabled strict host key checking, but the ancestor setting won")
	}
	config, err = Discover(root)
	if err != nil {
		t.Fatal(err)
	}
	if !config.VMDConfig.StrictHostKeyChecking {
		t.Fatal("root .vm.cfg did not enable strict host key checking")
	}
}

func TestCompressionSettings(t *testing.T) {
	for _, test := range []struct {
		name, config string
		fail         bool
	}{
		{"override", "compression:\n  level: better\n  workers: 2\n  parallel-blocks: false\n", false},
		{"zero", "compression:\n  workers: 0\n", true},
		{"negative", "compression:\n  workers: -1\n", true},
		{"excessive", "compression:\n  workers: 33\n", true},
		{"level", "compression:\n  level: nonsense\n", true},
		{"unknown", "compression:\n  unknown: true\n", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), Filename)
			if err := os.WriteFile(path, []byte(test.config), 0600); err != nil {
				t.Fatal(err)
			}
			got, err := Load(path)
			if test.fail {
				if err == nil {
					t.Fatal("accepted invalid compression config")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			c := got.VMDConfig.Compression
			if c.Level != "better" || c.Workers != 2 || c.ParallelBlocks {
				t.Fatalf("settings lost: %+v", c)
			}
		})
	}
}

func TestSnapshotCaptureWorkers(t *testing.T) {
	for _, tc := range []struct {
		value string
		want  int
		fail  bool
	}{
		{"1", 1, false}, {"2", 2, false}, {"8", 8, false}, {"0", 0, true}, {"-1", 0, true}, {"9", 0, true},
	} {
		t.Run(tc.value, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), Filename)
			if err := os.WriteFile(path, []byte("snapshot:\n  capture-workers: "+tc.value+"\n"), 0600); err != nil {
				t.Fatal(err)
			}
			got, err := Load(path)
			if tc.fail {
				if err == nil {
					t.Fatal("accepted invalid worker count")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got.VMDConfig.SnapshotCaptureWorkers != tc.want {
				t.Fatalf("workers=%d", got.VMDConfig.SnapshotCaptureWorkers)
			}
		})
	}
}

func TestSnapshotMigrationBandwidth(t *testing.T) {
	for _, tc := range []struct {
		value string
		want  int64
		fail  bool
	}{
		{"", 1024, false}, {"128", 128, false}, {"512", 512, false}, {"1024", 1024, false},
		{"1", 1, false}, {"8796093022207", 8796093022207, false},
		{"0", 0, true}, {"-1", 0, true}, {"8796093022208", 0, true}, {"1.5", 0, true}, {"fast", 0, true}, {"true", 0, true}, {"9223372036854775808", 0, true},
	} {
		t.Run(tc.value, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), Filename)
			content := "snapshot:\n  capture-workers: 2\n"
			if tc.value != "" {
				content += "  migration-bandwidth-mib: " + tc.value + "\n"
			}
			if err := os.WriteFile(path, []byte(content), 0600); err != nil {
				t.Fatal(err)
			}
			got, err := Load(path)
			if tc.fail {
				if err == nil {
					t.Fatal("accepted invalid bandwidth")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got.VMDConfig.SnapshotMigrationBandwidthMiB != tc.want {
				t.Fatalf("bandwidth=%d", got.VMDConfig.SnapshotMigrationBandwidthMiB)
			}
		})
	}
}

func TestVirtualMediaLimits(t *testing.T) {
	// capped sets the action timeout and caps every phase timeout at it, so only
	// the virtual-media settings can be refused.
	capped := func(action string) string {
		content := "timeouts:\n"
		for _, key := range []string{"action", "reconciliation", "startup-reconciliation", "image-validation", "image-build", "image-pack", "image-unpack", "image-pull", "image-push", "disk-clone", "runtime-launch", "graceful-shutdown", "forced-shutdown", "runtime-control", "runtime-observation", "network-operation", "network-namespace-stop", "database-lock", "publication", "power-request", "cleanup", "finalization"} {
			content += "  " + key + ": " + action + "\n"
		}
		return content
	}
	const mibProblem = "  problem: virtual-media.max-upload-mib must be an integer between 1 and 8192"
	inconsistent := func(received, expected string) string {
		return "  problem: timeout settings are inconsistent\n  system error:\n    vm daemon configuration is invalid\n      setting: virtual_media_import_timeout\n      received timeout: " + received + "\n      expected: " + expected
	}
	for _, tc := range []struct {
		content    string
		wantMiB    int64
		wantImport time.Duration
		// refusal is the diagnostic after its source line; empty means Load succeeds.
		refusal string
	}{
		{content: "log-level: info\n", wantMiB: 4096, wantImport: 30 * time.Second},
		{content: capped("5s"), wantMiB: 4096, wantImport: 5 * time.Second},
		{content: capped("500us"), wantMiB: 4096, wantImport: 500 * time.Microsecond},
		{content: "virtual-media:\n  max-upload-mib: 8192\ntimeouts:\n  virtual-media-import: 30m\n", wantMiB: 8192, wantImport: 30 * time.Minute},
		{content: "virtual-media:\n  max-upload-mib: 1\ntimeouts:\n  virtual-media-import: 750ms\n", wantMiB: 1, wantImport: 750 * time.Millisecond},
		{content: "timeouts:\n  virtual-media-import: 500us\n", wantMiB: 4096, wantImport: 500 * time.Microsecond},
		{content: "virtual-media:\n  max-upload-mib: 0\n", refusal: mibProblem},
		{content: "virtual-media:\n  max-upload-mib: 8193\n", refusal: mibProblem},
		{content: "virtual-media:\n  max-upload-mib: 1.5\n", refusal: "  problem: malformed YAML\n  system error: virtual-media.max-upload-mib must be an integer, received \"1.5\""},
		{content: "virtual-media:\n  max-upload-bytes: 1\n", refusal: "  problem: field \"max-upload-bytes\" is not supported\n  system error:\n    yaml: unmarshal errors:\n      line 2: field max-upload-bytes not found in type projectconfig.fileVirtualMediaConfig"},
		{content: "timeouts:\n  virtual-media-import: 31m\n", refusal: inconsistent("31m0s", "no greater than 30m0s")},
		{content: capped("1m") + "  virtual-media-import: 2m\n", refusal: inconsistent("2m0s", "no greater than action_timeout (1m0s)")},
	} {
		t.Run(tc.content, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), Filename)
			if err := os.WriteFile(path, []byte(tc.content), 0600); err != nil {
				t.Fatal(err)
			}
			got, err := Load(path)
			if tc.refusal != "" {
				want := "project configuration is invalid\n  source: " + path + "\n" + tc.refusal
				if err == nil || err.Error() != want {
					t.Fatalf("Load() = %v, want\n%s", err, want)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got.VMDConfig.VirtualMediaMaxUploadMiB != tc.wantMiB || got.VMDConfig.VirtualMediaImportTimeout != tc.wantImport {
				t.Fatalf("limits = %d MiB / %s, want %d MiB / %s", got.VMDConfig.VirtualMediaMaxUploadMiB, got.VMDConfig.VirtualMediaImportTimeout, tc.wantMiB, tc.wantImport)
			}
		})
	}
}

func TestProjectVMMBuildID(t *testing.T) {
	id := strings.Repeat("0123456789abcdef", 4)
	digits := strings.Repeat("0", 64)
	for _, tc := range []struct{ name, body, want string }{
		{"unset", "", ""},
		{"block", "vmm:\n  build-id: " + id + "\n", id},
		{"quoted digits", "vmm: {build-id: \"" + digits + "\"}\n", digits},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			legacyID := strings.Repeat("a", 64)
			writeConfig(t, dir, "qemu_runtime_path: /opt/qemu\nqemu_runtime_build_id: "+legacyID+"\n"+tc.body)
			cfg, err := Discover(dir)
			if err != nil {
				t.Fatal(err)
			}
			if cfg.VMDConfig.VMMBuildID != tc.want || cfg.VMDConfig.QEMURuntimeBuildID != legacyID || cfg.VMDConfig.QEMURuntimePath != "/opt/qemu" {
				t.Fatalf("unexpected runtime settings: %+v", cfg.VMDConfig)
			}
		})
	}
}

func TestLoadRejectsInvalidVMMBuildID(t *testing.T) {
	id := strings.Repeat("a", 64)
	const (
		mapping   = "vmm must be a mapping containing build-id"
		stringID  = "vmm.build-id must be a string without aliases or explicit tags"
		invalidID = "vmm.build-id is invalid\n  system error: VMM build ID must contain exactly 64 lowercase hexadecimal characters"
	)
	for _, tc := range []struct{ name, body, problem string }{
		{"null mapping", "vmm: null", mapping},
		{"sequence", "vmm: [build-id]", mapping},
		{"scalar", "vmm: " + id, mapping},
		{"mapping alias", "native-qemu: &q {}\nvmm: *q", mapping},
		{"empty mapping", "vmm: {}", "vmm.build-id is required"},
		{"unknown", "vmm: {build-id: " + id + ", other: true}", `field "other" is not supported in vmm`},
		{"duplicate", "vmm: {build-id: " + id + ", build-id: " + id + "}", "vmm.build-id is duplicated"},
		{"missing value", "vmm:\n  build-id:", stringID},
		{"null", "vmm: {build-id: null}", stringID},
		{"boolean", "vmm: {build-id: true}", stringID},
		{"numeric", "vmm: {build-id: " + strings.Repeat("0", 64) + "}", stringID},
		{"tagged", "vmm: {build-id: !!str " + strings.Repeat("0", 64) + "}", stringID},
		{"alias", "state-dir: &id " + id + "\nvmm: {build-id: *id}", stringID},
		{"empty", `vmm: {build-id: ""}`, invalidID},
		{"whitespace", "vmm: {build-id: \" " + id + "\"}", invalidID},
		{"uppercase", "vmm: {build-id: " + strings.ToUpper(id) + "}", invalidID},
		{"short", "vmm: {build-id: " + id[1:] + "}", invalidID},
		{"nonhex", "vmm: {build-id: " + id[1:] + "g}", invalidID},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeConfig(t, dir, tc.body+"\n")
			path := filepath.Join(dir, Filename)
			_, err := Load(path)
			want := "project configuration is invalid\n  source: " + path + "\n  problem: " + tc.problem
			if !diagnostic.IsCode(err, diagnostic.CodeInvalidInput) || err.Error() != want {
				t.Fatalf("Load() error = %v, want %s", err, want)
			}
		})
	}
}

func TestNativeQEMUDownloadConfiguration(t *testing.T) {
	for _, contents := range []string{
		"native-qemu: {}\n",
		"native-qemu:\n  source-url: https://mirror.example/qemu.tar.xz\n  qmp-wheel-url: file:///cache/qmp.whl\n",
	} {
		dir := t.TempDir()
		writeConfig(t, dir, contents)
		config, err := Discover(dir)
		if err != nil {
			t.Fatal(err)
		}
		source, wheel := "", ""
		if strings.Contains(contents, "source-url") {
			source, wheel = "https://mirror.example/qemu.tar.xz", "file:///cache/qmp.whl"
		}
		if config.VMDConfig.NativeQEMUSourceURL != source || config.VMDConfig.NativeQEMUQMPWheelURL != wheel {
			t.Fatalf("download configuration = %+v", config.VMDConfig)
		}
	}
}

func TestNativeQEMUChecksumConfiguration(t *testing.T) {
	dir := t.TempDir()
	digest := strings.Repeat("a", 64)
	writeConfig(t, dir, "native-qemu:\n  source-sha256: "+digest+"\n  qmp-wheel-sha256: "+digest+"\n")
	config, err := Discover(dir)
	if err != nil {
		t.Fatal(err)
	}
	if config.VMDConfig.NativeQEMUSourceSHA256 != digest || config.VMDConfig.NativeQEMUQMPSHA256 != digest {
		t.Fatal("lost checksum settings")
	}
	config.VMDConfig.NativeQEMUSourceSHA256 = "invalid"
	err = config.VMDConfig.Validate()
	want := "native QEMU checksum is invalid\n  setting: native-qemu.source-sha256\n  hint: use a 64-character hexadecimal SHA-256 digest"
	if err == nil || err.Error() != want {
		t.Fatalf("error = %v", err)
	}
}

func TestPreinstalledRuntimeConfiguration(t *testing.T) {
	root := t.TempDir()
	id := strings.Repeat("a", 64)
	writeConfig(t, root, "qemu_runtime_path: /opt/vmctl/qemu/test\nqemu_runtime_build_id: "+id+"\n")
	config, err := Discover(root)
	if err != nil || config.VMDConfig.QEMURuntimePath != "/opt/vmctl/qemu/test" || config.VMDConfig.QEMURuntimeBuildID != id {
		t.Fatalf("configuration: %#v %v", config, err)
	}
}
func TestPrebuiltRuntimeConfiguration(t *testing.T) {
	root := t.TempDir()
	digest := strings.Repeat("b", 64)
	writeConfig(t, root, "native-qemu:\n  prebuilt-url: https://mirror.example/runtime.tar.gz\n  prebuilt-sha256: "+digest+"\n")
	config, err := Discover(root)
	if err != nil || config.VMDConfig.QEMUPrebuiltURL != "https://mirror.example/runtime.tar.gz" || config.VMDConfig.QEMUPrebuiltSHA256 != digest {
		t.Fatalf("configuration: %#v %v", config, err)
	}
}
