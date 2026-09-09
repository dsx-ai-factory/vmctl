// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package subprocess

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/nvidia-dev/vmctl/internal/commandlog"
	internalerrors "github.com/nvidia-dev/vmctl/internal/errors"
	"github.com/nvidia-dev/vmctl/internal/invocation"
	"github.com/nvidia-dev/vmctl/internal/processgroup"
)

const DebugDirectoryEnvironment = "VM_SUBCOMMAND_DEBUG_DIR"

const (
	maximumCapturedOutput = 16 << 20
)

var operationPattern = regexp.MustCompile(`^[A-Za-z0-9]+(?:[ -][A-Za-z0-9]+)*$`)

// Spec describes one managed, non-interactive subprocess. Environment entries
// are passed to the child but are intentionally never included in debug logs.
type Spec struct {
	Operation   string
	Executable  string
	Arguments   []string
	Directory   string
	Environment []string
	ExtraFiles  []*os.File
	Stdin       io.Reader
	Stdout      io.Writer
	Stderr      io.Writer
	// CaptureOutput includes stdout in the bounded failure detail even when no
	// debug directory is configured. Use only for non-interactive tool output.
	CaptureOutput bool
}

// Failure preserves the subprocess error and any independent debug-log write
// failure. Its Error method deliberately returns only the subprocess error.
type Failure struct {
	Err              error
	Output           string
	ProcessSucceeded bool
	ExitSignal       syscall.Signal
	LogPath          string
	LogProblem       string
	LogErr           error
}

func (f *Failure) Error() string {
	if f == nil || f.Err == nil {
		return "subprocess failed"
	}
	return f.Err.Error()
}

func (f *Failure) Unwrap() []error {
	if f == nil {
		return nil
	}
	result := []error{f.Err}
	if f.LogErr != nil {
		result = append(result, errors.Join(internalerrors.ErrInformational, f.LogErr))
	}
	return result
}

func (f *Failure) DebugLogPath() string {
	if f == nil {
		return ""
	}
	return f.LogPath
}

func (f *Failure) DebugLogProblem() string {
	if f == nil {
		return ""
	}
	return f.LogProblem
}

func (f *Failure) DebugOutput() string {
	if f == nil {
		return ""
	}
	return f.Output
}

// Run executes a managed subprocess. Successful commands never create debug
// artifacts. Failed commands create one only when VM_SUBCOMMAND_DEBUG_DIR is
// nonempty and safe.
func Run(ctx context.Context, spec Spec) error {
	_, err := execute(ctx, spec, false)
	return err
}

// Output is Run with captured stdout returned on success. Stderr participates
// in a debug artifact on failure but is never mixed into successful output.
func Output(ctx context.Context, spec Spec) ([]byte, error) {
	return execute(ctx, spec, true)
}

func execute(ctx context.Context, spec Spec, returnOutput bool) ([]byte, error) {
	if !operationPattern.MatchString(spec.Operation) {
		return nil, fmt.Errorf("invalid managed subprocess operation")
	}
	baseEnvironment, scopedEnvironment := invocation.Environ(ctx)
	debugDirectory := os.Getenv(DebugDirectoryEnvironment)
	if scopedEnvironment {
		debugDirectory, _ = lookupEnvironment(baseEnvironment, DebugDirectoryEnvironment)
	}
	captureDebug := debugDirectory != ""
	bundle := commandlog.FailureBundleFromContext(ctx)
	if spec.Directory == "" {
		if directory, ok := invocation.Directory(ctx); ok {
			spec.Directory = directory
		}
	}

	command := exec.CommandContext(ctx, spec.Executable, spec.Arguments...) // #nosec G204 -- this package is the audited argv-based subprocess boundary and never invokes a shell
	processgroup.ConfigureCancellation(command)
	command.Dir = spec.Directory
	command.ExtraFiles = spec.ExtraFiles
	command.Stdin = spec.Stdin
	if scopedEnvironment || len(spec.Environment) != 0 {
		if !scopedEnvironment {
			baseEnvironment = os.Environ()
		}
		command.Env = append(baseEnvironment, spec.Environment...)
	}
	if bundle != nil {
		bundle.AddEnvironment(command.Environ())
	}

	var stdout bytes.Buffer
	combined := commandlog.NewBuffer(maximumCapturedOutput)
	stdoutWriters := make([]io.Writer, 0, 3)
	// Capture before forwarding so output-writer errors cannot hide the last
	// available diagnostic record.
	if captureDebug || spec.CaptureOutput || bundle != nil {
		stdoutWriters = append(stdoutWriters, combined)
	}
	if returnOutput {
		stdoutWriters = append(stdoutWriters, &stdout)
	}
	if spec.Stdout != nil {
		stdoutWriters = append(stdoutWriters, spec.Stdout)
	}
	command.Stdout = joinedWriter(stdoutWriters)

	stderrWriters := make([]io.Writer, 0, 2)
	stderrWriters = append(stderrWriters, combined)
	if spec.Stderr != nil {
		stderrWriters = append(stderrWriters, spec.Stderr)
	}
	command.Stderr = joinedWriter(stderrWriters)

	started := time.Now().UTC()
	err := command.Run()
	finished := time.Now().UTC()
	if bundle != nil {
		bundle.Record(commandRecord(spec), started, finished, command.ProcessState, combined.Snapshot(), err)
	}
	if err == nil {
		return stdout.Bytes(), nil
	}
	failure := &Failure{Err: err, Output: string(combined.Snapshot().Data), ProcessSucceeded: command.ProcessState != nil && command.ProcessState.Success()}
	if command.ProcessState != nil {
		if status, ok := command.ProcessState.Sys().(syscall.WaitStatus); ok && status.Signaled() {
			failure.ExitSignal = status.Signal()
		}
	}
	if captureDebug {
		path, problem, logErr := commandlog.WriteDebugLog(debugDirectory, commandRecord(spec), started, finished, command.ProcessState, combined.Snapshot(), err)
		failure.LogPath, failure.LogProblem, failure.LogErr = path, problem, logErr
	}
	return nil, failure
}

func lookupEnvironment(environment []string, name string) (string, bool) {
	prefix := name + "="
	for index := len(environment) - 1; index >= 0; index-- {
		if strings.HasPrefix(environment[index], prefix) {
			return strings.TrimPrefix(environment[index], prefix), true
		}
	}
	return "", false
}

func joinedWriter(writers []io.Writer) io.Writer {
	switch len(writers) {
	case 0:
		return io.Discard
	case 1:
		return writers[0]
	default:
		return io.MultiWriter(writers...)
	}
}

func commandRecord(spec Spec) commandlog.Command {
	return commandlog.Command{
		Operation: spec.Operation, Executable: spec.Executable,
		Arguments: spec.Arguments, Directory: spec.Directory, Environment: spec.Environment,
	}
}
