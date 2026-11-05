// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package qemu

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/nvidia-dev/vmctl/internal/action"
	"github.com/nvidia-dev/vmctl/internal/architecture"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
)

const (
	tpmSocketName = "swtpm.sock"
	tpmPIDName    = "swtpm.pid"
	tpmLogName    = "swtpm.log"
	// tpmStateFile is the swtpm TPM 2.0 state that holds the endorsement key,
	// its certificate and the NV indexes.
	tpmStateFile = "tpm2-00.permall"
)

// swtpmLocalCATools lists where distributions install swtpm_setup's
// certificate tool.
var swtpmLocalCATools = []string{
	"/usr/lib/aarch64-linux-gnu/swtpm/swtpm-localca",
	"/usr/lib/x86_64-linux-gnu/swtpm/swtpm-localca",
	"/usr/bin/swtpm_localca",
}

// lookTPMExecutable is replaced in tests.
var lookTPMExecutable = exec.LookPath

// tpmDevice is the TPM 2.0 front end each guest platform's firmware
// discovers: a CRB interface on x86_64 and a sysbus TIS device on Arm virt.
func tpmDevice(guestISA string) string {
	if guestISA == architecture.AArch64 {
		return "tpm-tis-device"
	}
	return "tpm-crb"
}

func tpmToolsUnavailable(missing string, cause error) error {
	return &diagnostic.Error{
		Code: diagnostic.CodeUnavailable, Summary: "TPM emulator is not installed",
		Fields: []diagnostic.Field{{Label: "required executable", Value: missing}},
		Hint:   "install swtpm and swtpm-tools on the host, or remove tpm from the machine", Cause: cause,
	}
}

// manufactureTPM gives a new TPM the endorsement-key and platform
// certificates real TPMs ship with, signed by the CA in caDir. Attestation
// refuses a TPM whose endorsement key has no certificate. An existing TPM is
// never manufactured again.
func manufactureTPM(ctx context.Context, runner Runner, stateDir, caDir, configDir string) error {
	if _, err := os.Stat(filepath.Join(stateDir, tpmStateFile)); err == nil {
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("inspect TPM state: %w", err)
	}
	tool := ""
	for _, candidate := range swtpmLocalCATools {
		if _, err := os.Stat(candidate); err == nil {
			tool = candidate
			break
		}
	}
	if tool == "" {
		return tpmToolsUnavailable("swtpm-localca", nil)
	}
	if err := os.MkdirAll(caDir, 0o700); err != nil {
		return fmt.Errorf("create TPM CA directory: %w", err)
	}
	// swtpm-localca creates its own CA in caDir when caDir holds none.
	files := map[string]string{
		"swtpm-localca.conf":    fmt.Sprintf("statedir = %[1]s\nsigningkey = %[1]s/signkey.pem\nissuercert = %[1]s/issuercert.pem\ncertserial = %[1]s/certserial\n", caDir),
		"swtpm-localca.options": "--platform-manufacturer vmctl\n--platform-version 2.1\n--platform-model vmctl\n",
		"swtpm_setup.conf": fmt.Sprintf("create_certs_tool = %s\ncreate_certs_tool_config = %s\ncreate_certs_tool_options = %s\n",
			tool, filepath.Join(configDir, "swtpm-localca.conf"), filepath.Join(configDir, "swtpm-localca.options")),
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(configDir, name), []byte(content), 0o600); err != nil {
			return fmt.Errorf("write %s: %w", name, err)
		}
	}
	if err := action.Do(ctx, "manufacture TPM", func() error {
		return runner.Run(ctx, "swtpm_setup", nil, "--tpm2", "--tpmstate", stateDir,
			"--config", filepath.Join(configDir, "swtpm_setup.conf"),
			"--create-ek-cert", "--create-platform-cert", "--lock-nvram", "--not-overwrite")
	}); err != nil {
		return fmt.Errorf("manufacture TPM: %w", err)
	}
	return nil
}

// startTPM launches a TPM 2.0 emulator whose state persists in
// request.TPMStateDir. With --terminate, swtpm exits once QEMU disconnects,
// so it follows the QEMU lifetime. The returned function stops an emulator
// that QEMU never took over.
func (c *Live) startTPM(ctx context.Context, request StartRequest, runtime Runtime, directory *os.File, directoryPath string) (func(), error) {
	noop := func() {}
	if request.TPMStateDir == "" || runtime.TPMSocketPath == "" {
		return noop, nil
	}
	for _, executable := range []string{"swtpm", "swtpm_setup"} {
		if _, err := lookTPMExecutable(executable); err != nil {
			return noop, tpmToolsUnavailable(executable, err)
		}
	}
	for _, stale := range []struct{ name, artifact string }{{tpmSocketName, "TPM socket"}, {tpmPIDName, "TPM PID file"}, {tpmLogName, "TPM log"}} {
		if err := action.Do(ctx, "remove stale "+stale.artifact, func() error {
			return removeRuntimeArtifact(directory, directoryPath, stale.name, stale.artifact)
		}); err != nil {
			return noop, err
		}
	}
	if err := os.MkdirAll(request.TPMStateDir, 0o700); err != nil {
		return noop, fmt.Errorf("create TPM state directory: %w", err)
	}
	runner := c.Runner
	if runner == nil {
		runner = execRunner{}
	}
	if err := manufactureTPM(ctx, runner, request.TPMStateDir, request.TPMCADir, directoryPath); err != nil {
		return noop, err
	}
	arguments := []string{"socket", "--tpm2",
		"--tpmstate", "dir=" + request.TPMStateDir,
		"--ctrl", "type=unixio,path=" + runtime.TPMSocketPath,
		"--pid", "file=" + runtime.TPMPIDFile,
		"--log", "file=" + filepath.Join(directoryPath, tpmLogName),
		"--daemon", "--terminate"}
	if err := action.Do(ctx, "start TPM emulator", func() error {
		return runner.Run(ctx, "swtpm", nil, arguments...)
	}); err != nil {
		return noop, fmt.Errorf("start swtpm: %w", err)
	}
	stop := func() {
		if pid, err := readPID(runtime.TPMPIDFile); err == nil {
			if process, findErr := os.FindProcess(pid); findErr == nil {
				_ = process.Kill()
			}
		}
	}
	stat := c.Stat
	if stat == nil {
		stat = os.Stat
	}
	for deadline := time.Now().Add(10 * time.Second); ; {
		if _, err := stat(runtime.TPMSocketPath); err == nil {
			return stop, nil
		}
		if err := ctx.Err(); err != nil {
			stop()
			return noop, err
		}
		if time.Now().After(deadline) {
			stop()
			return noop, errors.New("swtpm socket did not appear")
		}
		time.Sleep(20 * time.Millisecond)
	}
}
