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
	"golang.org/x/sys/unix"
)

const (
	workerRecordVersion            = 1
	workerObservationAttempts      = 3
	workerObservationRetryInterval = 10 * time.Millisecond
)

type workerObservationState uint8

const (
	workerObservationIndeterminate workerObservationState = iota
	workerObservationStale
	workerObservationOwned
	workerObservationForeign
)

type workerObservation struct {
	state  workerObservationState
	detail string
}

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
			return warnings, readErr
		}
		observation, observationErr := l.observeStable(ctx, record)
		if observationErr != nil && observation.state != workerObservationIndeterminate {
			return warnings, fmt.Errorf("inspect dangling command worker %d: %w", record.PID, observationErr)
		}
		switch observation.state {
		case workerObservationStale:
			if removeErr := os.Remove(path); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
				warnings = append(warnings, fmt.Errorf("remove stale command worker record %s: %w", path, removeErr))
			}
			continue
		case workerObservationForeign:
			return warnings, fmt.Errorf("dangling command worker %d ownership cannot be confirmed: %s", record.PID, observation.detail)
		case workerObservationIndeterminate:
			if observationErr == nil {
				observationErr = errors.New("ownership observation is indeterminate")
			}
			return warnings, fmt.Errorf("inspect dangling command worker %d: %w", record.PID, observationErr)
		case workerObservationOwned:
			// Continue below and stop the exact owned process group.
		default:
			return warnings, fmt.Errorf("inspect dangling command worker %d: unknown observation state", record.PID)
		}
		if err := l.stop(ctx, record); err != nil {
			return warnings, err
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
	if pgid != pid {
		return workerRecord{}, fmt.Errorf("command worker %d ownership cannot be recorded: process group %d does not identify the worker as its leader", pid, pgid)
	}
	if conflict := workerOwnershipMarkerConflict(command.Env, record.Generation); conflict != "" {
		return workerRecord{}, fmt.Errorf("command worker %d ownership cannot be recorded: %s", pid, conflict)
	}
	confirmedPGID, err := l.getpgid()(pid)
	if err != nil {
		if errors.Is(err, syscall.ESRCH) {
			return workerRecord{}, nil
		}
		return workerRecord{}, fmt.Errorf("recheck command worker process group: %w", err)
	}
	if confirmedPGID != record.ProcessGroup {
		return workerRecord{}, fmt.Errorf("command worker %d ownership cannot be recorded: process group changed from %d to %d", pid, record.ProcessGroup, confirmedPGID)
	}
	confirmedExecutable, err := l.readlink()(fmt.Sprintf("/proc/%d/exe", pid))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return workerRecord{}, nil
		}
		return workerRecord{}, fmt.Errorf("recheck command worker executable: %w", err)
	}
	if confirmedExecutable != record.Executable {
		return workerRecord{}, fmt.Errorf("command worker %d ownership cannot be recorded: executable changed from %s to %s", pid, record.Executable, confirmedExecutable)
	}
	matched, _, err := l.inspector().Match(identity)
	if err != nil {
		return workerRecord{}, fmt.Errorf("recheck command worker identity: %w", err)
	}
	if !matched {
		return workerRecord{}, nil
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

func (l *WorkerLedger) observe(record workerRecord) (workerObservation, error) {
	identity := runtimeprocess.Identity{PID: record.PID, StartTime: record.StartTime, HostBootID: record.HostBootID}
	matched, _, err := l.inspector().Match(identity)
	if err != nil {
		return workerObservation{state: workerObservationIndeterminate}, err
	}
	if !matched {
		return workerObservation{state: workerObservationStale}, nil
	}

	var conflict string
	if record.ProcessGroup != record.PID {
		conflict = fmt.Sprintf("saved process group %d does not identify leader PID %d", record.ProcessGroup, record.PID)
	}
	if conflict == "" {
		pgid, pgidErr := l.getpgid()(record.PID)
		if pgidErr != nil {
			if errors.Is(pgidErr, syscall.ESRCH) {
				return workerObservation{state: workerObservationStale}, nil
			}
			return workerObservation{state: workerObservationIndeterminate}, fmt.Errorf("inspect process group: %w", pgidErr)
		}
		if pgid != record.ProcessGroup {
			conflict = fmt.Sprintf("observed process group %d does not match saved process group %d", pgid, record.ProcessGroup)
		}
	}
	if conflict == "" {
		executable, executableErr := l.readlink()(fmt.Sprintf("/proc/%d/exe", record.PID))
		if executableErr != nil {
			if errors.Is(executableErr, os.ErrNotExist) {
				return workerObservation{state: workerObservationStale}, nil
			}
			return workerObservation{state: workerObservationIndeterminate}, fmt.Errorf("inspect executable: %w", executableErr)
		}
		if executable != record.Executable {
			conflict = fmt.Sprintf("observed executable %s does not match saved executable %s", executable, record.Executable)
		}
	}
	if conflict == "" {
		environment, environmentErr := l.readFile()(fmt.Sprintf("/proc/%d/environ", record.PID))
		if environmentErr != nil {
			if errors.Is(environmentErr, os.ErrNotExist) {
				return workerObservation{state: workerObservationStale}, nil
			}
			return workerObservation{state: workerObservationIndeterminate}, fmt.Errorf("inspect environment: %w", environmentErr)
		}
		conflict = workerOwnershipMarkerConflict(strings.Split(string(environment), "\x00"), record.Generation)
	}

	// Re-read the durable identity after inspecting the mutable procfs metadata.
	// A disappearance or PID reuse during inspection makes this record stale,
	// rather than making an incomplete observation look like a foreign process.
	matched, _, err = l.inspector().Match(identity)
	if err != nil {
		return workerObservation{state: workerObservationIndeterminate}, fmt.Errorf("recheck process identity: %w", err)
	}
	if !matched {
		return workerObservation{state: workerObservationStale}, nil
	}
	if conflict != "" {
		return workerObservation{state: workerObservationForeign, detail: conflict}, nil
	}
	return workerObservation{state: workerObservationOwned}, nil
}

func (l *WorkerLedger) observeStable(ctx context.Context, record workerRecord) (workerObservation, error) {
	var previous workerObservation
	var previousErr error
	for attempt := range workerObservationAttempts {
		observation, observationErr := l.observe(record)
		if observation.state == workerObservationStale || observation.state == workerObservationOwned {
			return observation, observationErr
		}
		if attempt > 0 && observationsAgree(previous, previousErr, observation, observationErr) {
			return observation, observationErr
		}
		previous = observation
		previousErr = observationErr
		if attempt+1 == workerObservationAttempts {
			break
		}
		timer := time.NewTimer(workerObservationRetryInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return workerObservation{state: workerObservationIndeterminate}, ctx.Err()
		case <-timer.C:
		}
	}
	return workerObservation{state: workerObservationIndeterminate}, errors.New("ownership evidence did not stabilize")
}

func observationsAgree(left workerObservation, leftErr error, right workerObservation, rightErr error) bool {
	if left.state != right.state {
		return false
	}
	switch left.state {
	case workerObservationForeign:
		return left.detail == right.detail
	case workerObservationIndeterminate:
		return fmt.Sprint(leftErr) == fmt.Sprint(rightErr)
	default:
		return true
	}
}

func workerOwnershipMarkerConflict(environment []string, generation string) string {
	wantChild := ChildEnvironment + "=1"
	wantGeneration := DaemonGenerationEnvironment + "=" + generation
	child, generationMatched := false, false
	for _, entry := range environment {
		child = child || entry == wantChild
		generationMatched = generationMatched || entry == wantGeneration
	}
	switch {
	case !child:
		return "daemon child ownership marker does not match"
	case !generationMatched:
		return "daemon generation ownership marker does not match"
	default:
		return ""
	}
}

func (l *WorkerLedger) stop(ctx context.Context, record workerRecord) (returnErr error) {
	pidfd, err := unix.PidfdOpen(record.PID, 0)
	if err != nil {
		if errors.Is(err, syscall.ESRCH) {
			return nil
		}
		return fmt.Errorf("open dangling command worker %d identity handle: %w", record.PID, err)
	}
	defer func() {
		if closeErr := unix.Close(pidfd); closeErr != nil {
			returnErr = errors.Join(returnErr, fmt.Errorf("close dangling command worker %d identity handle: %w", record.PID, closeErr))
		}
	}()

	identity := runtimeprocess.Identity{PID: record.PID, StartTime: record.StartTime, HostBootID: record.HostBootID}
	matched, _, err := l.inspector().Match(identity)
	if err != nil {
		return fmt.Errorf("recheck dangling command worker %d before stopping it: %w", record.PID, err)
	}
	if !matched {
		return nil
	}
	if err := unix.PidfdSendSignal(pidfd, unix.SIGSTOP, nil, 0); err != nil {
		if errors.Is(err, syscall.ESRCH) {
			return nil
		}
		return fmt.Errorf("stabilize dangling command worker %d: %w", record.PID, err)
	}
	stopped := true
	defer func() {
		if returnErr == nil || !stopped {
			return
		}
		if resumeErr := unix.PidfdSendSignal(pidfd, unix.SIGCONT, nil, 0); resumeErr != nil && !errors.Is(resumeErr, syscall.ESRCH) {
			returnErr = errors.Join(returnErr, fmt.Errorf("resume dangling command worker %d after failed reconciliation: %w", record.PID, resumeErr))
		}
	}()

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
		matched, observed, matchErr := l.inspector().Match(identity)
		if matchErr != nil {
			return fmt.Errorf("wait for dangling command worker %d to stop: %w", record.PID, matchErr)
		}
		if !matched {
			return nil
		}
		if observed.State == 'T' || observed.State == 't' {
			break
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("wait for dangling command worker %d to stop: %w", record.PID, ctx.Err())
		case <-timeout.C:
			return fmt.Errorf("dangling command worker %d did not stop before termination", record.PID)
		case <-ticker.C:
		}
	}

	pgid, err := l.getpgid()(record.PID)
	if err != nil {
		if errors.Is(err, syscall.ESRCH) {
			return nil
		}
		return fmt.Errorf("recheck dangling command worker %d process group: %w", record.PID, err)
	}
	if pgid != record.ProcessGroup {
		return fmt.Errorf("dangling command worker %d changed from saved process group %d to process group %d", record.PID, record.ProcessGroup, pgid)
	}
	if err := l.kill()(-record.ProcessGroup, syscall.SIGKILL); err != nil {
		return fmt.Errorf("stop dangling command worker process group %d: %w", record.ProcessGroup, err)
	}
	stopped = false

	for {
		matched, _, err := l.inspector().Match(identity)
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
