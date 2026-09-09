// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package subprocess

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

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
	bundle := failureBundleFromContext(ctx)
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
		bundle.addEnvironment(command.Environ())
	}

	var stdout bytes.Buffer
	combined := newLockedBuffer(maximumCapturedOutput)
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
		bundle.record(spec, started, finished, command.ProcessState, combined.Snapshot(), err)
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
		path, problem, logErr := writeDebugLog(debugDirectory, spec, started, finished, command.ProcessState, combined.Snapshot(), err)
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

type lockedBuffer struct {
	mu    sync.Mutex
	limit int
	total int64
	data  []byte
}

func newLockedBuffer(limit int) *lockedBuffer { return &lockedBuffer{limit: limit} }

func (b *lockedBuffer) Write(data []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	written := len(data)
	b.total += int64(written)
	if b.limit <= 0 {
		return written, nil
	}
	if len(b.data)+written <= b.limit {
		b.data = append(b.data, data...)
		return written, nil
	}
	prefixLimit := b.limit / 2
	suffixLimit := b.limit - prefixLimit
	combined := make([]byte, 0, len(b.data)+written)
	combined = append(combined, b.data...)
	combined = append(combined, data...)
	prefix := bytes.Clone(combined[:min(prefixLimit, len(combined))])
	suffixStart := max(len(combined)-suffixLimit, len(prefix))
	suffix := bytes.Clone(combined[suffixStart:])
	b.data = append(prefix, suffix...)
	return written, nil
}

type capturedOutput struct {
	Data        []byte
	Total       int64
	PrefixBytes int
	Truncated   bool
}

func (b *lockedBuffer) Snapshot() capturedOutput {
	b.mu.Lock()
	defer b.mu.Unlock()
	truncated := b.total > int64(len(b.data))
	prefixBytes := len(b.data)
	if truncated {
		prefixBytes = min(b.limit/2, len(b.data))
	}
	return capturedOutput{Data: bytes.Clone(b.data), Total: b.total, PrefixBytes: prefixBytes, Truncated: truncated}
}

func writeDebugLog(rawDirectory string, spec Spec, started, finished time.Time, processState *os.ProcessState, output capturedOutput, commandErr error) (path, problem string, returnErr error) {
	directory, displayDirectory, err := secureDirectory(rawDirectory, os.Geteuid())
	if err != nil {
		return "", debugProblem(err), err
	}
	suffix := make([]byte, 6)
	if _, err := io.ReadFull(rand.Reader, suffix); err != nil {
		return "", "debug log name could not be generated", err
	}
	operation := strings.ReplaceAll(spec.Operation, " ", "-")
	filename := started.Format("20060102T150405.000000000Z") + "-" + operation + "-" + hex.EncodeToString(suffix) + ".log"
	displayPath := filepath.Join(displayDirectory, filename)
	root, err := os.OpenRoot(directory)
	if err != nil {
		return "", "debug directory could not be opened safely", err
	}
	defer func() {
		if closeErr := root.Close(); closeErr != nil {
			if returnErr == nil {
				path, problem, returnErr = "", "debug directory could not be closed", closeErr
			} else {
				returnErr = errors.Join(returnErr, closeErr)
			}
		}
	}()
	file, err := root.OpenFile(filename, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", "debug log could not be created", err
	}
	complete := false
	fileClosed := false
	defer func() {
		var cleanupErr error
		if !fileClosed {
			cleanupErr = file.Close()
		}
		if !complete {
			if removeErr := root.Remove(filename); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
				cleanupErr = errors.Join(cleanupErr, removeErr)
			}
		}
		if cleanupErr != nil {
			returnErr = errors.Join(returnErr, cleanupErr)
		}
	}()
	if err := file.Chmod(0o600); err != nil {
		return "", "debug log permissions could not be secured", err
	}

	if err := writeEnvelope(file, spec, started, finished, processState, output, commandErr); err != nil {
		return "", "debug log could not be written", err
	}
	if err := file.Sync(); err != nil {
		return "", "debug log could not be written", err
	}
	if err := file.Close(); err != nil {
		return "", "debug log could not be written", err
	}
	fileClosed = true
	complete = true
	return displayPath, "", nil
}

func writeEnvelope(writer io.Writer, spec Spec, started, finished time.Time, processState *os.ProcessState, output capturedOutput, commandErr error) error {
	arguments, argumentEncoding, err := encodeArguments(spec.Arguments)
	if err != nil {
		return err
	}
	directory := spec.Directory
	if directory == "" {
		directory, err = os.Getwd()
	} else {
		directory, err = filepath.Abs(directory)
	}
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(writer, "operation: %s\nexecutable: %s\n", spec.Operation, spec.Executable); err != nil {
		return err
	}
	if argumentEncoding != "json" {
		if _, err := fmt.Fprintf(writer, "arguments encoding: %s\n", argumentEncoding); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintf(writer, "arguments: %s\nworking directory: %s\nstarted: %s\nfinished: %s\n",
		arguments, directory, started.Format(time.RFC3339Nano), finished.Format(time.RFC3339Nano)); err != nil {
		return err
	}
	if processState == nil {
		if _, err := fmt.Fprintf(writer, "exit status: unavailable\nstart error: %s\n", commandErr); err != nil {
			return err
		}
	} else if status, ok := processState.Sys().(syscall.WaitStatus); ok && status.Signaled() {
		if _, err := fmt.Fprintf(writer, "exit signal: %s\n", status.Signal()); err != nil {
			return err
		}
	} else if _, err := fmt.Fprintf(writer, "exit status: %d\n", processState.ExitCode()); err != nil {
		return err
	}
	if utf8.Valid(output.Data) {
		if _, err := writeOutputHeader(writer, "utf-8", output); err != nil {
			return err
		}
		_, err = writer.Write(output.Data)
		return err
	}
	encoded := base64.StdEncoding.EncodeToString(output.Data)
	if _, err := writeOutputHeader(writer, "base64", output); err != nil {
		return err
	}
	_, err = io.WriteString(writer, encoded)
	return err
}

func encodeArguments(arguments []string) ([]byte, string, error) {
	if arguments == nil {
		arguments = []string{}
	}
	encoding := "json"
	encodedValues := arguments
	for _, argument := range arguments {
		if !utf8.ValidString(argument) {
			encoding = "base64-json"
			encodedValues = make([]string, len(arguments))
			for index, value := range arguments {
				encodedValues[index] = base64.StdEncoding.EncodeToString([]byte(value))
			}
			break
		}
	}
	var result bytes.Buffer
	encoder := json.NewEncoder(&result)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(encodedValues); err != nil {
		return nil, "", err
	}
	return bytes.TrimSuffix(result.Bytes(), []byte("\n")), encoding, nil
}

func writeOutputHeader(writer io.Writer, encoding string, output capturedOutput) (int, error) {
	if !output.Truncated {
		return fmt.Fprintf(writer, "output encoding: %s\noutput bytes: %d\n--- combined output ---\n", encoding, output.Total)
	}
	suffixBytes := len(output.Data) - output.PrefixBytes
	return fmt.Fprintf(writer, "output encoding: %s\noutput bytes: %d\ncaptured prefix bytes: %d\ncaptured suffix bytes: %d\nomitted bytes: %d\n--- combined output (prefix then suffix) ---\n",
		encoding, output.Total, output.PrefixBytes, suffixBytes, output.Total-int64(len(output.Data)))
}

type directoryError struct {
	problem string
	cause   error
}

func (e *directoryError) Error() string { return e.problem }
func (e *directoryError) Unwrap() error { return e.cause }

func secureDirectory(raw string, expectedUID int) (string, string, error) {
	display := filepath.Clean(raw)
	absolute, err := filepath.Abs(display)
	if err != nil {
		return "", "", &directoryError{problem: "debug directory path is invalid", cause: err}
	}
	volume := filepath.VolumeName(absolute)
	current := string(filepath.Separator)
	if volume != "" {
		current = volume + string(filepath.Separator)
	}
	remainder := strings.TrimPrefix(absolute, current)
	for _, component := range strings.Split(remainder, string(filepath.Separator)) {
		if component == "" {
			continue
		}
		current = filepath.Join(current, component)
		info, statErr := os.Lstat(current)
		if errors.Is(statErr, os.ErrNotExist) {
			mkdirErr := os.Mkdir(current, 0o700)
			if mkdirErr != nil && !errors.Is(mkdirErr, os.ErrExist) {
				return "", "", &directoryError{problem: "debug directory could not be created", cause: mkdirErr}
			}
			if mkdirErr == nil {
				if chmodErr := os.Chmod(current, 0o700); chmodErr != nil { // #nosec G302 -- directories require execute permission and 0700 is owner-only
					return "", "", &directoryError{problem: "debug directory permissions could not be secured", cause: chmodErr}
				}
			}
			info, statErr = os.Lstat(current)
		}
		if statErr != nil {
			return "", "", &directoryError{problem: "debug directory cannot be inspected", cause: statErr}
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return "", "", &directoryError{problem: "debug directory path contains a symbolic link"}
		}
		if !info.IsDir() {
			return "", "", &directoryError{problem: "debug directory path contains a non-directory"}
		}
	}
	info, err := os.Lstat(absolute)
	if err != nil {
		return "", "", &directoryError{problem: "debug directory cannot be inspected", cause: err}
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || int(stat.Uid) != expectedUID {
		return "", "", &directoryError{problem: "debug directory is not owned by the current user"}
	}
	if info.Mode().Perm() != 0o700 {
		return "", "", &directoryError{problem: "debug directory permissions are not 0700"}
	}
	return absolute, display, nil
}

func debugProblem(err error) string {
	var directoryErr *directoryError
	if errors.As(err, &directoryErr) {
		return directoryErr.problem
	}
	return "debug log could not be written"
}
