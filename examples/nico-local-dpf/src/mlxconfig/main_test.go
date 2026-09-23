// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"errors"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
)

// Run the upstream NPD check with only nsenter replaced. Disabling shell glob
// expansion models the container where the host's regular-file MST alias is
// absent. The shim must resolve it after entering the host mount namespace.
func TestNodeProblemDetectorCommand(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, mode string
		devices    []string
		wantOK     bool
	}{
		{"embedded", "1", []string{"mt41692_pciconf0"}, true},
		{"separated", "0", []string{"mt41692_pciconf0"}, false},
		{"unconfigured", "", []string{"mt41692_pciconf0"}, false},
		{"invalid-mode", "9", []string{"mt41692_pciconf0"}, false},
		{"missing-device", "1", nil, false},
		{"unsupported-device", "1", []string{"mt99999_pciconf0"}, false},
		{"ambiguous-device", "1", []string{"mt41692_pciconf0", "mt99999_pciconf0"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state, mst := t.TempDir(), t.TempDir()
			for _, device := range tc.devices {
				if err := os.WriteFile(filepath.Join(mst, device), []byte("02:00:00:01:00:01\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			statePath := filepath.Join(state, "nvconfig", "0000_03_00_0")
			if err := os.MkdirAll(filepath.Dir(statePath), 0o755); err != nil {
				t.Fatal(err)
			}
			config := []byte("set INTERNAL_CPU_MODEL=" + tc.mode + "\n")
			if err := os.WriteFile(statePath, config, 0o644); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command("bash", "-c", `
set -f
nsenter() {
  [[ "$1 $2 $3" == '--target 1 --mount' ]] || return 2
  shift 3
  if [[ "$1 $2" == 'which mlxconfig' ]]; then return 0; fi
  [[ "$1" == mlxconfig && "$3" == '/dev/mst/mt*_pciconf0' ]] || return 2
  shift
  "$MLXCONFIG_TEST_BINARY" -test.run='^TestMlxconfigCommandProcess$' -- "$@"
}
source testdata/check_dpu_mode.sh
`)
			cmd.Env = append(os.Environ(), "MLXCONFIG_TEST_PROCESS=1", "MLXCONFIG_TEST_BINARY="+executable,
				"NICO_LOCAL_HARDWARE_STATE_DIR="+state, "NICO_LOCAL_HARDWARE_MST_ROOT="+mst)
			output, err := cmd.CombinedOutput()
			if tc.wantOK {
				if err != nil {
					t.Fatalf("upstream NPD command rejected configured embedded device: %v\n%s", err, output)
				}
			} else {
				if err == nil {
					t.Fatalf("upstream NPD command accepted unhealthy firmware: %s", output)
				}
				if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 1 || !bytes.Contains(output, []byte("expected EMBEDDED mode")) {
					t.Fatalf("unexpected command failure: %v\n%s", err, output)
				}
			}
			after, err := os.ReadFile(statePath)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(config, after) {
				t.Fatal("health query changed firmware state")
			}
		})
	}
}

func TestMlxconfigCommandProcess(t *testing.T) {
	if os.Getenv("MLXCONFIG_TEST_PROCESS") != "1" {
		return
	}
	for index, arg := range os.Args {
		if arg != "--" {
			continue
		}
		if err := run(os.Args[index+1:], os.Stdout, os.Getenv); err != nil {
			log.Print(err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	t.Fatal("missing subprocess argument delimiter")
}

func TestMSTQueryDiagnostics(t *testing.T) {
	root := t.TempDir()
	getenv := func(string) string { return root }
	if _, err := resolveMSTQuery(getenv); err == nil {
		t.Fatal("empty MST directory should fail")
	} else {
		want := "MST query requires exactly one supported modeled device\n  expected device: " +
			filepath.Join(root, "mt41692_pciconf0") + "\n  matching device count: 0"
		if err.Error() != want {
			t.Fatalf("diagnostic = %q, want %q", err.Error(), want)
		}
	}
	root = filepath.Join(root, "absent")
	if _, err := resolveMSTQuery(getenv); err == nil {
		t.Fatal("missing MST directory should fail")
	} else {
		var diagnosticError *diagnostic.Error
		var pathError *os.PathError
		if !errors.As(err, &diagnosticError) || diagnosticError.Code != diagnostic.CodeUnavailable ||
			!errors.As(err, &pathError) || !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("lost structured filesystem cause: %v", err)
		}
		want := "Cannot inspect modeled MST devices\n  expected directory: " + root + "\n  system error: " + pathError.Error()
		if err.Error() != want {
			t.Fatalf("diagnostic = %q, want %q", err.Error(), want)
		}
	}
}

func TestQueryConfiguredCPUModeThroughMSTAlias(t *testing.T) {
	for _, mode := range []struct{ value, want string }{
		{"1", "EMBEDDED_CPU(1)"}, {"0", "SEPARATED_HOST(0)"},
	} {
		t.Run(mode.value, func(t *testing.T) {
			directory := t.TempDir()
			getenv := func(name string) string {
				if name == "NICO_LOCAL_HARDWARE_STATE_DIR" {
					return directory
				}
				return ""
			}
			output, err := os.CreateTemp(t.TempDir(), "query")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := output.Close(); err != nil {
					t.Error(err)
				}
			})
			if err := run([]string{"-d", "0000:03:00.0", "-y", "--with_default", "set", "INTERNAL_CPU_MODEL=" + mode.value}, output, getenv); err != nil {
				t.Fatal(err)
			}
			statePath := filepath.Join(directory, "nvconfig", "0000_03_00_0")
			before, err := os.ReadFile(statePath)
			if err != nil {
				t.Fatal(err)
			}
			if err := run([]string{"-d", "/dev/mst/mt41692_pciconf0", "q", "INTERNAL_CPU_MODEL"}, output, getenv); err != nil {
				t.Fatalf("node-problem-detector query failed: %v", err)
			}
			actual, err := os.ReadFile(output.Name())
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(actual), "INTERNAL_CPU_MODEL "+mode.want) {
				t.Fatalf("query did not report configured firmware state: %q", actual)
			}
			after, err := os.ReadFile(statePath)
			if err != nil {
				t.Fatal(err)
			}
			if string(before) != string(after) {
				t.Fatal("query modified firmware state")
			}
		})
	}
}

func TestQueryDoesNotInventUnconfiguredMode(t *testing.T) {
	directory := t.TempDir()
	getenv := func(string) string { return directory }
	output, err := os.CreateTemp(t.TempDir(), "query")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := output.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := run([]string{"-d", "/dev/mst/mt41692_pciconf0", "q", "INTERNAL_CPU_MODEL"}, output, getenv); err == nil {
		t.Fatal("unconfigured firmware query should fail")
	}
	if err := run([]string{"-d", "0000:03:00.0", "-y", "set", "INTERNAL_CPU_MODEL=9"}, output, getenv); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"-d", "/dev/mst/mt41692_pciconf0", "q", "INTERNAL_CPU_MODEL"}, output, getenv); err == nil {
		t.Fatal("unknown firmware mode should fail")
	}
}
