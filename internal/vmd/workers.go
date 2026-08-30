// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package vmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	runtimeprocess "github.com/nvidia-dev/vmctl/internal/reconcile/process"
	"github.com/nvidia-dev/vmctl/internal/vmdconfig"
)

const workerRecordVersion = 1

type workerRecord struct {
	Version            int           `json:"version"`
	Generation         string        `json:"generation"`
	PID                int           `json:"pid"`
	ProcessGroup       int           `json:"process_group"`
	StartTime          uint64        `json:"start_time"`
	HostBootID         string        `json:"host_boot_id"`
	Executable         string        `json:"executable"`
	TerminationTimeout time.Duration `json:"termination_timeout,omitempty"`
	path               string
}

type WorkerLedger struct {
	Directory          string
	Generation         string
	TerminationTimeout time.Duration
	Inspector          runtimeprocess.Inspector
	ReadFile           func(string) ([]byte, error)
	Readlink           func(string) (string, error)
	Getpgid            func(int) (int, error)
	Kill               func(int, syscall.Signal) error
}

func NewWorkerLedger(directory, generation string, configs ...vmdconfig.VMDConfig) *WorkerLedger {
	config := vmdconfig.Default()
	if len(configs) > 0 && configs[0] != (vmdconfig.VMDConfig{}) {
		config = configs[0]
	}
	return &WorkerLedger{
		Directory: directory, Generation: generation, TerminationTimeout: config.WorkerTerminationTimeout, Inspector: runtimeprocess.Live(),
		ReadFile: os.ReadFile, Readlink: os.Readlink, Getpgid: syscall.Getpgid, Kill: syscall.Kill,
	}
}

func (l *WorkerLedger) Prepare(ctx context.Context) ([]error, error) {
	if strings.TrimSpace(l.Directory) == "" || strings.TrimSpace(l.Generation) == "" {
		return nil, errors.New("worker ledger configuration is incomplete")
	}
	if err := os.MkdirAll(l.Directory, 0o700); err != nil {
		return nil, fmt.Errorf("create worker ledger directory: %w", err)
	}
	if err := os.Chmod(l.Directory, 0o700); err != nil { // #nosec G302 -- directories require execute permission and 0700 is owner-only
		return nil, fmt.Errorf("protect worker ledger directory: %w", err)
	}
	entries, err := os.ReadDir(l.Directory)
	if err != nil {
		return nil, fmt.Errorf("read worker ledger: %w", err)
	}
	var warnings []error
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		if err := ctx.Err(); err != nil {
			return warnings, err
		}
		path := filepath.Join(l.Directory, entry.Name())
		record, readErr := l.read(path)
		if readErr != nil {
			warnings = append(warnings, readErr)
			continue
		}
		matched, _, matchErr := l.inspector().Match(runtimeprocess.Identity{PID: record.PID, StartTime: record.StartTime, HostBootID: record.HostBootID})
		if matchErr != nil {
			warnings = append(warnings, fmt.Errorf("inspect dangling command worker %d: %w", record.PID, matchErr))
			continue
		}
		if !matched {
			if removeErr := os.Remove(path); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
				warnings = append(warnings, fmt.Errorf("remove stale command worker record %s: %w", path, removeErr))
			}
			continue
		}
		owned, ownedErr := l.owned(record)
		if ownedErr != nil {
			warnings = append(warnings, ownedErr)
			continue
		}
		if !owned {
			warnings = append(warnings, fmt.Errorf("dangling command worker %d does not match its saved daemon identity", record.PID))
			continue
		}
		if err := l.stop(ctx, record); err != nil {
			warnings = append(warnings, err)
			continue
		}
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			warnings = append(warnings, fmt.Errorf("remove pruned command worker record %s: %w", path, err))
		}
	}
	return warnings, nil
}

func (l *WorkerLedger) Register(command *exec.Cmd, configs ...vmdconfig.VMDConfig) (_ workerRecord, returnErr error) {
	if command == nil || command.Process == nil {
		return workerRecord{}, errors.New("command worker process is unavailable")
	}
	pid := command.Process.Pid
	identity, err := l.inspector().Identity(pid)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return workerRecord{}, nil
		}
		return workerRecord{}, fmt.Errorf("inspect command worker identity: %w", err)
	}
	pgid, err := l.getpgid()(pid)
	if err != nil {
		if errors.Is(err, syscall.ESRCH) {
			return workerRecord{}, nil
		}
		return workerRecord{}, fmt.Errorf("inspect command worker process group: %w", err)
	}
	executable, err := l.readlink()(fmt.Sprintf("/proc/%d/exe", pid))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return workerRecord{}, nil
		}
		return workerRecord{}, fmt.Errorf("inspect command worker executable: %w", err)
	}
	record := workerRecord{
		Version: workerRecordVersion, Generation: l.Generation, PID: pid, ProcessGroup: pgid,
		StartTime: identity.StartTime, HostBootID: identity.HostBootID, Executable: executable,
	}
	if len(configs) > 0 && configs[0] != (vmdconfig.VMDConfig{}) {
		if err := configs[0].Validate(); err != nil {
			return workerRecord{}, err
		}
		record.TerminationTimeout = configs[0].WorkerTerminationTimeout
	}
	payload, err := json.Marshal(record)
	if err != nil {
		return workerRecord{}, fmt.Errorf("encode command worker record: %w", err)
	}
	payload = append(payload, '\n')
	temporary, err := os.CreateTemp(l.Directory, ".worker-*")
	if err != nil {
		return workerRecord{}, fmt.Errorf("create command worker record: %w", err)
	}
	temporaryPath := temporary.Name()
	committed := false
	defer func() {
		if !committed {
			if removeErr := os.Remove(temporaryPath); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
				returnErr = errors.Join(returnErr, fmt.Errorf("remove temporary command worker record: %w", removeErr))
			}
		}
	}()
	if err := temporary.Chmod(0o600); err != nil {
		return workerRecord{}, errors.Join(err, temporary.Close())
	}
	if _, err := temporary.Write(payload); err != nil {
		return workerRecord{}, errors.Join(err, temporary.Close())
	}
	if err := temporary.Sync(); err != nil {
		return workerRecord{}, errors.Join(err, temporary.Close())
	}
	if err := temporary.Close(); err != nil {
		return workerRecord{}, err
	}
	record.path = filepath.Join(l.Directory, strconv.Itoa(pid)+".json")
	if err := os.Rename(temporaryPath, record.path); err != nil {
		return workerRecord{}, fmt.Errorf("publish command worker record: %w", err)
	}
	committed = true
	if err := syncParentDirectory(record.path); err != nil {
		removeErr := os.Remove(record.path)
		if removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
			return workerRecord{}, errors.Join(fmt.Errorf("synchronize command worker record: %w", err), fmt.Errorf("remove unsynchronized command worker record: %w", removeErr))
		}
		return workerRecord{}, fmt.Errorf("synchronize command worker record: %w", err)
	}
	return record, nil
}

func (l *WorkerLedger) Remove(record workerRecord) error {
	if record.path == "" {
		return nil
	}
	if err := os.Remove(record.path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove command worker record: %w", err)
	}
	return nil
}

func (l *WorkerLedger) read(path string) (workerRecord, error) {
	payload, err := l.readFile()(path)
	if err != nil {
		return workerRecord{}, fmt.Errorf("read command worker record %s: %w", path, err)
	}
	var record workerRecord
	if err := json.Unmarshal(payload, &record); err != nil {
		return workerRecord{}, fmt.Errorf("decode command worker record %s: %w", path, err)
	}
	if record.Version != workerRecordVersion || record.PID < 1 || record.ProcessGroup < 1 || record.StartTime == 0 || record.HostBootID == "" || record.Generation == "" || record.Executable == "" {
		return workerRecord{}, fmt.Errorf("command worker record %s is invalid", path)
	}
	record.path = path
	return record, nil
}

func (l *WorkerLedger) owned(record workerRecord) (bool, error) {
	if record.ProcessGroup != record.PID {
		return false, nil
	}
	pgid, err := l.getpgid()(record.PID)
	if err != nil {
		if errors.Is(err, syscall.ESRCH) {
			return false, nil
		}
		return false, fmt.Errorf("inspect dangling command worker process group: %w", err)
	}
	if pgid != record.ProcessGroup {
		return false, nil
	}
	executable, err := l.readlink()(fmt.Sprintf("/proc/%d/exe", record.PID))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, fmt.Errorf("inspect dangling command worker executable: %w", err)
	}
	if executable != record.Executable {
		return false, nil
	}
	environment, err := l.readFile()(fmt.Sprintf("/proc/%d/environ", record.PID))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, fmt.Errorf("inspect dangling command worker environment: %w", err)
	}
	wantChild := ChildEnvironment + "=1"
	wantGeneration := DaemonGenerationEnvironment + "=" + record.Generation
	child, generation := false, false
	for _, entry := range strings.Split(string(environment), "\x00") {
		child = child || entry == wantChild
		generation = generation || entry == wantGeneration
	}
	return child && generation, nil
}

func (l *WorkerLedger) stop(ctx context.Context, record workerRecord) error {
	if err := l.kill()(-record.ProcessGroup, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
		return fmt.Errorf("stop dangling command worker process group %d: %w", record.ProcessGroup, err)
	}
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	terminationTimeout := record.TerminationTimeout
	if terminationTimeout <= 0 {
		terminationTimeout = l.TerminationTimeout
	}
	if terminationTimeout <= 0 {
		terminationTimeout = vmdconfig.Default().WorkerTerminationTimeout
	}
	timeout := time.NewTimer(terminationTimeout)
	defer timeout.Stop()
	for {
		matched, _, err := l.inspector().Match(runtimeprocess.Identity{PID: record.PID, StartTime: record.StartTime, HostBootID: record.HostBootID})
		if err != nil {
			return fmt.Errorf("wait for dangling command worker %d: %w", record.PID, err)
		}
		if !matched {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("wait for dangling command worker %d: %w", record.PID, ctx.Err())
		case <-timeout.C:
			return fmt.Errorf("dangling command worker %d did not exit after SIGKILL", record.PID)
		case <-ticker.C:
		}
	}
}

func (l *WorkerLedger) inspector() runtimeprocess.Inspector {
	if l.Inspector.ReadFile == nil {
		return runtimeprocess.Live()
	}
	return l.Inspector
}

func (l *WorkerLedger) readFile() func(string) ([]byte, error) {
	if l.ReadFile != nil {
		return l.ReadFile
	}
	return os.ReadFile
}

func (l *WorkerLedger) readlink() func(string) (string, error) {
	if l.Readlink != nil {
		return l.Readlink
	}
	return os.Readlink
}

func (l *WorkerLedger) getpgid() func(int) (int, error) {
	if l.Getpgid != nil {
		return l.Getpgid
	}
	return syscall.Getpgid
}

func (l *WorkerLedger) kill() func(int, syscall.Signal) error {
	if l.Kill != nil {
		return l.Kill
	}
	return syscall.Kill
}
