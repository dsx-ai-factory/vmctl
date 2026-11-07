// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package qemu

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/nvidia-dev/vmctl/internal/action"
	"github.com/nvidia-dev/vmctl/internal/architecture"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/hostcheck"
)

const (
	tpmSocketName = "swtpm.sock"
	tpmPIDName    = "swtpm.pid"
	tpmLogName    = "swtpm.log"
	// tpmStateFile is the swtpm TPM 2.0 state that holds the endorsement key,
	// its certificate and the NV indexes.
	tpmStateFile = "tpm2-00.permall"
	// tpmManufacturedFile marks a TPM state directory whose manufacturing
	// finished: swtpm_setup created the endorsement key and wrote both
	// certificates. swtpm writes tpmStateFile before its certificate tool
	// runs, so that file alone does not mean the TPM is complete.
	tpmManufacturedFile = "vmctl-manufactured.json"
	// tpmStagingSuffix names the sibling directory a new TPM is manufactured
	// in. It is renamed to the state directory only once complete, so the
	// state directory is either absent or fully manufactured.
	tpmStagingSuffix = ".manufacturing"
)

// tpmManufactureRecord is the content of tpmManufacturedFile.
type tpmManufactureRecord struct {
	Version             int  `json:"version"`
	EKCertificate       bool `json:"ek_certificate"`
	PlatformCertificate bool `json:"platform_certificate"`
}

func (r tpmManufactureRecord) complete() bool {
	return r.Version == 1 && r.EKCertificate && r.PlatformCertificate
}

// swtpmLocalCATools lists where distributions install swtpm_setup's
// certificate tool; vm doctor checks the same paths.
var swtpmLocalCATools = hostcheck.SwtpmLocalCATools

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
// refuses a TPM whose endorsement key has no certificate.
//
// A TPM is manufactured in a sibling staging directory. Only after
// swtpm_setup and its certificate tool succeed is the completion record
// written there (atomically) and the staging directory renamed to stateDir.
// An interrupted run therefore leaves no stateDir, and the next call starts
// over from a fresh staging directory. A stateDir with a valid completion
// record is never manufactured again, so the TPM keeps its identity.
//
// A stateDir without the record can only come from manufacturing that never
// finished, including state written before this record existed. Its
// endorsement key may lack certificates and nothing cheap can tell, so it is
// discarded and the TPM manufactured again. A record that exists but cannot
// be read is not discarded: that is damage to a completed TPM, and replacing
// it would silently change the TPM's identity.
func manufactureTPM(ctx context.Context, runner Runner, stateDir, caDir, configDir string) error {
	complete, err := tpmManufactured(stateDir)
	if err != nil || complete {
		return err
	}
	if _, err := os.Lstat(stateDir); err == nil {
		if err := action.Do(ctx, "discard incomplete TPM state", func() error {
			return discardTPMDir(stateDir)
		}); err != nil {
			return fmt.Errorf("discard incomplete TPM state: %w", err)
		}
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
	staging := stateDir + tpmStagingSuffix
	if err := discardTPMDir(staging); err != nil {
		return fmt.Errorf("discard interrupted TPM manufacturing: %w", err)
	}
	if err := os.MkdirAll(staging, 0o700); err != nil {
		return fmt.Errorf("create TPM staging directory: %w", err)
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
		return runner.Run(ctx, "swtpm_setup", nil, "--tpm2", "--tpmstate", staging,
			"--config", filepath.Join(configDir, "swtpm_setup.conf"),
			"--create-ek-cert", "--create-platform-cert", "--lock-nvram", "--not-overwrite")
	}); err != nil {
		return fmt.Errorf("manufacture TPM: %w", err)
	}
	if info, err := os.Stat(filepath.Join(staging, tpmStateFile)); err != nil || !info.Mode().IsRegular() {
		return fmt.Errorf("manufacture TPM: swtpm_setup left no %s", tpmStateFile)
	}
	record, err := json.Marshal(tpmManufactureRecord{Version: 1, EKCertificate: true, PlatformCertificate: true})
	if err != nil {
		return err
	}
	if err := writeFileSynced(staging, tpmManufacturedFile, record); err != nil {
		return fmt.Errorf("record TPM manufacturing: %w", err)
	}
	if err := os.Rename(staging, stateDir); err != nil {
		return fmt.Errorf("commit manufactured TPM: %w", err)
	}
	if err := syncDir(filepath.Dir(stateDir)); err != nil {
		return fmt.Errorf("commit manufactured TPM: %w", err)
	}
	return nil
}

// tpmManufactured reports whether stateDir holds a completely manufactured
// TPM. A missing directory is not an error.
func tpmManufactured(stateDir string) (bool, error) {
	data, err := os.ReadFile(filepath.Join(stateDir, tpmManufacturedFile)) // #nosec G304 -- fixed record name in the machine's managed TPM state directory
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("inspect TPM state: %w", err)
	}
	var record tpmManufactureRecord
	if err := json.Unmarshal(data, &record); err != nil || !record.complete() {
		return false, damagedTPM(stateDir, "its manufacturing record is unreadable")
	}
	if info, err := os.Stat(filepath.Join(stateDir, tpmStateFile)); err != nil || !info.Mode().IsRegular() {
		return false, damagedTPM(stateDir, "its state file is missing")
	}
	return true, nil
}

func damagedTPM(stateDir, reason string) error {
	return &diagnostic.Error{
		Code: diagnostic.CodeConflict, Summary: "TPM state is damaged: " + reason,
		Fields: []diagnostic.Field{{Label: "TPM state", Value: stateDir}},
		Hint:   "remove the TPM state directory to manufacture a new TPM; the machine's TPM identity changes",
	}
}

// discardTPMDir removes a TPM state or staging directory that does not hold
// a completed TPM. Only that one directory is removed.
func discardTPMDir(path string) error {
	if path == "" || filepath.Clean(path) == string(filepath.Separator) {
		return fmt.Errorf("refusing to remove %q", path)
	}
	if err := os.RemoveAll(path); err != nil {
		return err
	}
	return syncDir(filepath.Dir(path))
}

func writeFileSynced(dir, name string, data []byte) error {
	temp, err := os.CreateTemp(dir, "."+name+".*")
	if err != nil {
		return err
	}
	tempName := temp.Name()
	defer func() { _ = os.Remove(tempName) }()
	if _, err := temp.Write(data); err != nil {
		_ = temp.Close()
		return err
	}
	if err := temp.Chmod(0o600); err != nil {
		_ = temp.Close()
		return err
	}
	if err := temp.Sync(); err != nil {
		_ = temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tempName, filepath.Join(dir, name)); err != nil {
		return err
	}
	return syncDir(dir)
}

func syncDir(path string) error {
	directory, err := os.Open(path) // #nosec G304 -- path is a managed TPM state directory or its parent being durably synchronized
	if err != nil {
		return err
	}
	defer func() { _ = directory.Close() }()
	return directory.Sync()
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
	// The state directory itself appears only once its TPM is manufactured.
	if err := os.MkdirAll(filepath.Dir(request.TPMStateDir), 0o700); err != nil {
		return noop, fmt.Errorf("create TPM state parent directory: %w", err)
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
