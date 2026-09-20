// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
)

func TestTranslateOnlyModeledPortType(t *testing.T) {
	for _, command := range []string{"ADD", "CHECK"} {
		t.Run(command, func(t *testing.T) {
			input := []byte(`{"cniVersion":"0.4.0","name":"test","type":"ovs","deviceID":"mlx5_core.sf.26","interface_type":"dpdk","bridge":"testbr","vlan":42,"ipam":{"type":"static","addresses":[{"address":"192.0.2.2/31"}]},"future":18446744073709551615,"prevResult":{"interfaces":[{"name":"tenant0"}]}}`)
			output, err := translate(command, "test0", input, func(id string) (bool, error) {
				if id != "mlx5_core.sf.26" {
					t.Fatalf("changed device ID: %q", id)
				}
				return true, nil
			})
			if err != nil {
				t.Fatal(err)
			}
			var before, after map[string]json.RawMessage
			if err := json.Unmarshal(input, &before); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(output, &after); err != nil {
				t.Fatal(err)
			}
			before["interface_type"] = json.RawMessage(`"system"`)
			if !reflect.DeepEqual(before, after) {
				t.Fatalf("unexpected translation: %s", output)
			}
		})
	}
}

func TestPassThrough(t *testing.T) {
	for _, tc := range []struct {
		name, command, input string
		modeled              bool
	}{
		{"physical", "ADD", `{"type":"ovs","deviceID":"mlx5_core.sf.26","interface_type":"dpdk"}`, false},
		{"system", "ADD", `{"type":"ovs","deviceID":"mlx5_core.sf.26","interface_type":"system"}`, true},
		{"no-device", "ADD", `{"type":"ovs","interface_type":"dpdk"}`, true},
		{"other-plugin", "ADD", `{"type":"bridge","deviceID":"mlx5_core.sf.26","interface_type":"dpdk"}`, true},
		{"version", "VERSION", `{}`, true},
		{"invalid-json", "ADD", `{`, true},
		{"invalid-field", "ADD", `{"type":"ovs","interface_type":42}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := translate(tc.command, "test0", []byte(tc.input), func(string) (bool, error) { return tc.modeled, nil })
			if err != nil {
				t.Fatal(err)
			}
			if string(out) != tc.input {
				t.Fatalf("pass-through changed: %s", out)
			}
		})
	}
}

func TestProbeErrorStopsDelegation(t *testing.T) {
	for _, command := range []string{"ADD", "CHECK"} {
		want := errors.New("device lookup failed")
		err := run(command, "test0", strings.NewReader(`{"type":"ovs","deviceID":"mlx5_core.sf.26","interface_type":"dpdk"}`), io.Discard, io.Discard,
			func(string) (bool, error) { return false, want },
			func([]byte, io.Writer, io.Writer) error { t.Fatal("called delegate after failed lookup"); return nil })
		if !errors.Is(err, want) {
			t.Fatalf("%s error = %v", command, err)
		}
	}
}

func TestDelegationPreservesResultAndError(t *testing.T) {
	want := errors.New("upstream attachment failed")
	var stdout, stderr bytes.Buffer
	err := run("ADD", "test0", strings.NewReader(`{}`), &stdout, &stderr, func(string) (bool, error) { return false, nil },
		func(input []byte, out, errout io.Writer) error {
			if string(input) != `{}` {
				t.Fatalf("input: %s", input)
			}
			if _, err := io.WriteString(out, `{"code":123,"msg":"original"}`); err != nil {
				return err
			}
			if _, err := io.WriteString(errout, "upstream diagnostic\n"); err != nil {
				return err
			}
			return want
		})
	if !errors.Is(err, want) || stdout.String() != `{"code":123,"msg":"original"}` || stderr.String() != "upstream diagnostic\n" {
		t.Fatalf("error=%v stdout=%q stderr=%q", err, stdout.String(), stderr.String())
	}
}

func TestInvokePreservesEnvironmentAndExit(t *testing.T) {
	t.Setenv("CNI_CONTAINERID", "test-container")
	var stdout, stderr bytes.Buffer
	err := invoke("/bin/sh", []string{"-c", `printf '%s' "$CNI_CONTAINERID"; cat; printf error >&2; exit 23`}, []byte("input"), &stdout, &stderr)
	var child *exec.ExitError
	if !errors.As(err, &child) || child.ExitCode() != 23 || stdout.String() != "test-containerinput" || stderr.String() != "error" {
		t.Fatalf("error=%v stdout=%q stderr=%q", err, stdout.String(), stderr.String())
	}
}

func TestDeviceRecognition(t *testing.T) {
	root := t.TempDir()
	sys := filepath.Join(root, "sys")
	model := filepath.Join(root, "model")
	bus := filepath.Join(model, "auxiliary", "devices")
	if err := os.MkdirAll(filepath.Join(bus, "mlx5_core.sf.26"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(sys, "bus", "auxiliary"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(bus, filepath.Join(sys, "bus", "auxiliary", "devices")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bus, "mlx5_core.sf.26", "sfnum"), []byte("26\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		id, kind string
		want     bool
	}{
		{"mlx5_core.sf.26", "veth", true}, {"mlx5_core.sf.26", "dummy", false},
		{"mlx5_core.sf.27", "veth", false}, {"0000:03:00.0", "veth", false},
		{"mlx5_core.sf.../26", "veth", false}, {"mlx5_core.sf.026", "veth", false},
	} {
		t.Run(tc.id+tc.kind, func(t *testing.T) {
			got, err := modeledDevice(sys, model, tc.id, func(name string) (string, error) {
				if name != "pf0sf26" {
					t.Fatalf("unexpected representor %s", name)
				}
				return tc.kind, nil
			})
			if err != nil || got != tc.want {
				t.Fatalf("modeled=%v err=%v", got, err)
			}
		})
	}
	// Same names on a different (physical) bus must not be translated.
	other := filepath.Join(root, "other")
	if err := os.MkdirAll(filepath.Join(other, "auxiliary", "devices"), 0o755); err != nil {
		t.Fatal(err)
	}
	got, err := modeledDevice(sys, other, "mlx5_core.sf.26", func(string) (string, error) { t.Fatal("queried unrelated bus"); return "", nil })
	if got || err != nil {
		t.Fatalf("physical bus modeled=%v err=%v", got, err)
	}
}

func TestDelegateDigestAndRecursion(t *testing.T) {
	path := filepath.Join(t.TempDir(), "upstream")
	data := []byte("pinned executable")
	if err := os.WriteFile(path, data, 0o755); err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256(data)
	digest := hex.EncodeToString(hash[:])
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := validateDelegate(path, digest, self); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ path, hash, self, message string }{
		{path, "wrong", self, "Upstream CNI executable does not match the pinned digest"},
		{path, digest, path, "CNI adapter cannot delegate to itself"},
		{"relative", digest, self, "CNI delegate must have an absolute path"},
	} {
		err := validateDelegate(tc.path, tc.hash, tc.self)
		var detail *diagnostic.Error
		if !errors.As(err, &detail) || err.Error() != tc.message {
			t.Fatalf("invalid-delegate diagnostic = %v, want %q", err, tc.message)
		}
	}
}

type brokenReader struct{ err error }

func (r brokenReader) Read([]byte) (int, error) { return 0, r.err }

func TestReadFailureIsNotDelegated(t *testing.T) {
	want := errors.New("read failed")
	err := run("ADD", "test0", brokenReader{want}, io.Discard, io.Discard, nil,
		func([]byte, io.Writer, io.Writer) error { t.Fatal("delegated unreadable input"); return nil })
	if !errors.Is(err, want) {
		t.Fatalf("lost read error: %v", err)
	}
}

func TestOnlyUpstreamExitIsAlreadyRendered(t *testing.T) {
	command := exec.Command("/bin/sh", "-c", "exit 17")
	err := command.Run()
	if err == nil {
		t.Fatal("expected failing fixture command")
	}
	probeErr := failure(diagnostic.CodeUnavailable, "Cannot inspect SF representor", err)
	var upstream *delegateFailure
	if errors.As(probeErr, &upstream) {
		t.Fatal("probe error was mistaken for an upstream protocol response")
	}
	delegateErr := invoke("/bin/sh", []string{"-c", "exit 17"}, nil, io.Discard, io.Discard)
	if !errors.As(delegateErr, &upstream) {
		t.Fatal("upstream exit lost its boundary marker")
	}
}
