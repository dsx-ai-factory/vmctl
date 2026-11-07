// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package qemu

import (
	"context"
	"errors"
	"fmt"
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
	if err := os.Mkdir(config, 0o700); err != nil {
		t.Fatal(err)
	}
	runner := &swtpmSetupRunner{}
	if err := manufactureTPM(context.Background(), runner, state, ca, config); err != nil {
		t.Fatal(err)
	}
	if len(runner.calls) != 1 || runner.calls[0][0] != "swtpm_setup" {
		t.Fatalf("calls = %v", runner.calls)
	}
	joined := strings.Join(runner.calls[0], " ")
	for _, want := range []string{"--tpmstate " + state + tpmStagingSuffix, "--create-ek-cert", "--create-platform-cert", "--not-overwrite"} {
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
	assertManufactured(t, state)
	if err := manufactureTPM(context.Background(), runner, state, ca, config); err != nil || len(runner.calls) != 1 {
		t.Fatalf("existing TPM state was manufactured again: %v %v", runner.calls, err)
	}
}

// swtpmSetupRunner stands in for swtpm_setup. Like swtpm_setup, it writes
// the TPM state file before its certificate tool runs; interrupt makes the
// certificate step fail after that, as when swtpm_setup is killed there.
type swtpmSetupRunner struct {
	calls     [][]string
	interrupt bool
	identity  string
}

func (r *swtpmSetupRunner) Run(_ context.Context, name string, _ []*os.File, args ...string) error {
	r.calls = append(r.calls, append([]string{name}, args...))
	for i, arg := range args {
		if arg == "--tpmstate" && i+1 < len(args) {
			identity := r.identity
			if identity == "" {
				identity = fmt.Sprintf("ek-%d", len(r.calls))
			}
			if err := os.WriteFile(filepath.Join(args[i+1], tpmStateFile), []byte(identity), 0o600); err != nil {
				return err
			}
		}
	}
	if r.interrupt {
		return errors.New("swtpm-localca: signal: killed")
	}
	return nil
}

func newTPMFixture(t *testing.T) (state, ca, config string) {
	t.Helper()
	dir := t.TempDir()
	tool := filepath.Join(dir, "swtpm-localca")
	if err := os.WriteFile(tool, nil, 0o700); err != nil {
		t.Fatal(err)
	}
	saved := swtpmLocalCATools
	t.Cleanup(func() { swtpmLocalCATools = saved })
	swtpmLocalCATools = []string{tool}
	config = filepath.Join(dir, "run")
	if err := os.Mkdir(config, 0o700); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, "machine", "tpm"), filepath.Join(dir, "tpm-ca"), config
}

func assertManufactured(t *testing.T, state string) {
	t.Helper()
	complete, err := tpmManufactured(state)
	if err != nil || !complete {
		t.Fatalf("TPM state not complete: %v %v", complete, err)
	}
	if _, err := os.Stat(state + tpmStagingSuffix); !os.IsNotExist(err) {
		t.Fatalf("staging directory left behind: %v", err)
	}
}

// swtpm writes tpm2-00.permall before its certificate tool runs. An
// interruption there must leave no state the next start treats as a
// finished TPM; the next start manufactures it again.
func TestInterruptedTPMManufacturingIsRetried(t *testing.T) {
	state, ca, config := newTPMFixture(t)
	if err := os.MkdirAll(filepath.Dir(state), 0o700); err != nil {
		t.Fatal(err)
	}
	interrupted := &swtpmSetupRunner{interrupt: true}
	if err := manufactureTPM(context.Background(), interrupted, state, ca, config); err == nil {
		t.Fatal("interrupted manufacturing reported success")
	}
	if _, err := os.Stat(state); !os.IsNotExist(err) {
		t.Fatalf("interrupted manufacturing left TPM state: %v", err)
	}
	if _, err := os.Stat(filepath.Join(state+tpmStagingSuffix, tpmStateFile)); err != nil {
		t.Fatalf("fixture did not simulate a partial state file: %v", err)
	}
	retry := &swtpmSetupRunner{}
	if err := manufactureTPM(context.Background(), retry, state, ca, config); err != nil {
		t.Fatal(err)
	}
	if len(retry.calls) != 1 {
		t.Fatalf("retry calls = %v", retry.calls)
	}
	assertManufactured(t, state)
}

// State left by an interrupted run before the completion record existed has
// a state file and no record. It is discarded and manufactured again rather
// than started without certificates.
func TestTPMStateWithoutCompletionRecordIsRemanufactured(t *testing.T) {
	state, ca, config := newTPMFixture(t)
	if err := os.MkdirAll(state, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(state, tpmStateFile), []byte("partial"), 0o600); err != nil {
		t.Fatal(err)
	}
	runner := &swtpmSetupRunner{identity: "fresh"}
	if err := manufactureTPM(context.Background(), runner, state, ca, config); err != nil {
		t.Fatal(err)
	}
	if len(runner.calls) != 1 {
		t.Fatalf("incomplete TPM state was not manufactured again: %v", runner.calls)
	}
	assertManufactured(t, state)
	if got, _ := os.ReadFile(filepath.Join(state, tpmStateFile)); string(got) != "fresh" {
		t.Fatalf("state file = %q", got)
	}
}

// A completed TPM keeps its identity across restarts.
func TestManufacturedTPMKeepsItsIdentity(t *testing.T) {
	state, ca, config := newTPMFixture(t)
	if err := os.MkdirAll(filepath.Dir(state), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := manufactureTPM(context.Background(), &swtpmSetupRunner{identity: "ek-original"}, state, ca, config); err != nil {
		t.Fatal(err)
	}
	again := &swtpmSetupRunner{}
	for range 2 {
		if err := manufactureTPM(context.Background(), again, state, ca, config); err != nil {
			t.Fatal(err)
		}
	}
	if len(again.calls) != 0 {
		t.Fatalf("manufactured TPM was manufactured again: %v", again.calls)
	}
	if got, _ := os.ReadFile(filepath.Join(state, tpmStateFile)); string(got) != "ek-original" {
		t.Fatalf("TPM identity changed: %q", got)
	}
}

// A damaged completion record, or a record whose state file is gone, is not
// silently replaced: that would change a provisioned TPM's identity.
func TestDamagedTPMStateIsReportedNotReplaced(t *testing.T) {
	for _, tc := range []struct {
		name, record string
		stateFile    bool
	}{
		{"truncated record", `{"version":1,"ek_cert`, true},
		{"incomplete record", `{"version":1,"ek_certificate":true}`, true},
		{"missing state file", `{"version":1,"ek_certificate":true,"platform_certificate":true}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state, ca, config := newTPMFixture(t)
			if err := os.MkdirAll(state, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(state, tpmManufacturedFile), []byte(tc.record), 0o600); err != nil {
				t.Fatal(err)
			}
			if tc.stateFile {
				if err := os.WriteFile(filepath.Join(state, tpmStateFile), []byte("ek"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			runner := &swtpmSetupRunner{}
			err := manufactureTPM(context.Background(), runner, state, ca, config)
			var diag *diagnostic.Error
			if !errors.As(err, &diag) || diag.Code != diagnostic.CodeConflict {
				t.Fatalf("err = %v", err)
			}
			if len(runner.calls) != 0 {
				t.Fatalf("damaged TPM state was replaced: %v", runner.calls)
			}
			if tc.stateFile {
				if got, _ := os.ReadFile(filepath.Join(state, tpmStateFile)); string(got) != "ek" {
					t.Fatalf("damaged TPM state was modified: %q", got)
				}
			}
		})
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
	if err := os.WriteFile(filepath.Join(state, tpmManufacturedFile), []byte(`{"version":1,"ek_certificate":true,"platform_certificate":true}`), 0o600); err != nil {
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
