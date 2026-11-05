// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package qemu

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
)

func TestTPMDeviceMatchesGuestArchitecture(t *testing.T) {
	for _, tc := range []struct{ arch, device string }{{"aarch64", "tpm-tis-device,tpmdev=vm-tpm"}, {"x86_64", "tpm-crb,tpmdev=vm-tpm"}} {
		request := StartRequest{Name: "host", Architecture: tc.arch, CPUs: 1, MemoryMiB: 512, TPMStateDir: "/state/machines/host/tpm"}
		runtime := plannedRuntime(request, "/run/vm/host/gen")
		if runtime.TPMSocketPath != "/run/vm/host/gen/swtpm.sock" || runtime.TPMPIDFile != "/run/vm/host/gen/swtpm.pid" {
			t.Fatalf("unexpected TPM runtime paths: %+v", runtime)
		}
		_, args, err := commandForHostKVM(request, runtime, tc.arch, true)
		if err != nil {
			t.Fatal(err)
		}
		joined := strings.Join(args, " ")
		for _, want := range []string{"-chardev socket,id=vm-tpm-chardev,path=/run/vm/host/gen/swtpm.sock", "-tpmdev emulator,id=vm-tpm,chardev=vm-tpm-chardev", "-device " + tc.device} {
			if !strings.Contains(joined, want) {
				t.Fatalf("%s: missing %q in %s", tc.arch, want, joined)
			}
		}
	}
}

func TestNoTPMUnlessRequested(t *testing.T) {
	request := StartRequest{Name: "host", Architecture: "aarch64", CPUs: 1, MemoryMiB: 512}
	runtime := plannedRuntime(request, "/run/vm/host/gen")
	_, args, err := commandForHostKVM(request, runtime, "aarch64", true)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.TPMSocketPath != "" || runtime.TPMPIDFile != "" || strings.Contains(strings.Join(args, " "), "tpm") {
		t.Fatalf("TPM enabled without a request: %+v %v", runtime, args)
	}
}

type recordingRunner struct{ calls [][]string }

func (r *recordingRunner) Run(_ context.Context, name string, _ []*os.File, args ...string) error {
	r.calls = append(r.calls, append([]string{name}, args...))
	return nil
}

// Attestation rejects a TPM without an endorsement-key certificate, so a new
// TPM is manufactured with one, exactly once.
func TestNewTPMGetsCertificatesOnce(t *testing.T) {
	dir := t.TempDir()
	tool := filepath.Join(dir, "swtpm-localca")
	if err := os.WriteFile(tool, nil, 0o700); err != nil {
		t.Fatal(err)
	}
	defer func(saved []string) { swtpmLocalCATools = saved }(swtpmLocalCATools)
	swtpmLocalCATools = []string{tool}
	state, ca, config := filepath.Join(dir, "tpm"), filepath.Join(dir, "tpm-ca"), filepath.Join(dir, "run")
	for _, d := range []string{state, config} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	runner := &recordingRunner{}
	if err := manufactureTPM(context.Background(), runner, state, ca, config); err != nil {
		t.Fatal(err)
	}
	if len(runner.calls) != 1 || runner.calls[0][0] != "swtpm_setup" {
		t.Fatalf("calls = %v", runner.calls)
	}
	joined := strings.Join(runner.calls[0], " ")
	for _, want := range []string{"--tpmstate " + state, "--create-ek-cert", "--create-platform-cert", "--not-overwrite"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing %q in %s", want, joined)
		}
	}
	localca, err := os.ReadFile(filepath.Join(config, "swtpm-localca.conf"))
	if err != nil || !strings.Contains(string(localca), "statedir = "+ca) {
		t.Fatalf("local CA config = %q, %v", localca, err)
	}
	if info, err := os.Stat(ca); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("CA directory = %v, %v", info, err)
	}
	if err := os.WriteFile(filepath.Join(state, tpmStateFile), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := manufactureTPM(context.Background(), runner, state, ca, config); err != nil || len(runner.calls) != 1 {
		t.Fatalf("existing TPM state was manufactured again: %v %v", runner.calls, err)
	}
}

func TestTPMWithoutSwtpmIsUnavailable(t *testing.T) {
	defer func(saved func(string) (string, error)) { lookTPMExecutable = saved }(lookTPMExecutable)
	lookTPMExecutable = func(name string) (string, error) { return "", errors.New(name + " not found") }
	dir := t.TempDir()
	directory, err := os.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = directory.Close() }()
	request := StartRequest{ID: "host", TPMStateDir: filepath.Join(dir, "tpm"), TPMCADir: filepath.Join(dir, "tpm-ca")}
	runner := &recordingRunner{}
	live := &Live{Runner: runner}
	_, err = live.startTPM(context.Background(), request, plannedRuntime(request, dir), directory, dir)
	var diag *diagnostic.Error
	if !errors.As(err, &diag) || diag.Code != diagnostic.CodeUnavailable {
		t.Fatalf("err = %v", err)
	}
	if len(runner.calls) != 0 {
		t.Fatalf("ran %v without swtpm", runner.calls)
	}
	if _, statErr := os.Stat(request.TPMStateDir); !os.IsNotExist(statErr) {
		t.Fatalf("TPM state created without swtpm: %v", statErr)
	}
}

func TestStartTPMLaunchesPersistentEmulator(t *testing.T) {
	defer func(saved func(string) (string, error)) { lookTPMExecutable = saved }(lookTPMExecutable)
	lookTPMExecutable = func(name string) (string, error) { return "/usr/bin/" + name, nil }
	dir := t.TempDir()
	state := filepath.Join(dir, "machine", "tpm")
	if err := os.MkdirAll(state, 0o700); err != nil {
		t.Fatal(err)
	}
	// An already-manufactured TPM keeps its identity: only swtpm runs.
	if err := os.WriteFile(filepath.Join(state, tpmStateFile), []byte("ek"), 0o600); err != nil {
		t.Fatal(err)
	}
	directory, err := os.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = directory.Close() }()
	for _, stale := range []string{tpmSocketName, tpmPIDName} {
		if err := os.WriteFile(filepath.Join(dir, stale), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	request := StartRequest{ID: "host", TPMStateDir: state, TPMCADir: filepath.Join(dir, "tpm-ca")}
	runtime := plannedRuntime(request, dir)
	runner := &recordingRunner{}
	sockets := 0
	live := &Live{Runner: runner, Stat: func(path string) (os.FileInfo, error) {
		if path == runtime.TPMSocketPath && len(runner.calls) == 1 {
			sockets++
			return os.Stat(dir)
		}
		return nil, os.ErrNotExist
	}}
	stop, err := live.startTPM(context.Background(), request, runtime, directory, dir)
	if err != nil || stop == nil {
		t.Fatal(err)
	}
	if len(runner.calls) != 1 || runner.calls[0][0] != "swtpm" || sockets != 1 {
		t.Fatalf("calls = %v sockets = %d", runner.calls, sockets)
	}
	joined := strings.Join(runner.calls[0], " ")
	for _, want := range []string{"socket --tpm2", "--tpmstate dir=" + state, "--ctrl type=unixio,path=" + runtime.TPMSocketPath, "--pid file=" + runtime.TPMPIDFile, "--terminate"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing %q in %s", want, joined)
		}
	}
	if got, err := os.ReadFile(filepath.Join(state, tpmStateFile)); err != nil || string(got) != "ek" {
		t.Fatalf("TPM state replaced: %q %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(dir, tpmPIDName)); !os.IsNotExist(err) {
		t.Fatalf("stale TPM PID file kept: %v", err)
	}
}
