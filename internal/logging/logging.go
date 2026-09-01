// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package logging provides the process-wide structured logger used by vm and
// its daemon workers. A daemon worker receives a dedicated inherited log file
// descriptor so operational logs remain separate from command output.
package logging

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strconv"
	"strings"
)

const DescriptorEnvironment = "VM_DAEMON_LOG_FD"

type Level string

type loggerContextKey struct{}

const (
	LevelDebug Level = "debug"
	LevelInfo  Level = "info"
	LevelWarn  Level = "warn"
	LevelError Level = "error"
)

func ParseLevel(value string) (Level, error) {
	level := Level(strings.ToLower(strings.TrimSpace(value)))
	if !level.Valid() {
		return "", fmt.Errorf("unsupported log level %q", value)
	}
	return level, nil
}

func (l Level) Valid() bool {
	switch l {
	case LevelDebug, LevelInfo, LevelWarn, LevelError:
		return true
	default:
		return false
	}
}

func New(output io.Writer, level Level) (*slog.Logger, error) {
	if output == nil {
		return nil, fmt.Errorf("log output is unavailable")
	}
	configured, err := slogLevel(level)
	if err != nil {
		return nil, err
	}
	return slog.New(slog.NewTextHandler(output, &slog.HandlerOptions{Level: configured})).With("process_pid", os.Getpid()), nil
}

func Configure(output io.Writer, level Level) error {
	logger, err := New(output, level)
	if err != nil {
		return err
	}
	slog.SetDefault(logger)
	return nil
}

func WithLogger(ctx context.Context, logger *slog.Logger) context.Context {
	if logger == nil {
		return ctx
	}
	return context.WithValue(ctx, loggerContextKey{}, logger)
}

// WorkerOutput returns the daemon-owned logging descriptor when one was
// supplied to a worker. Ordinary processes and older daemons use fallback.
func WorkerOutput(fallback io.Writer, lookup func(string) (string, bool)) (io.Writer, error) {
	if lookup == nil {
		lookup = os.LookupEnv
	}
	raw, exists := lookup(DescriptorEnvironment)
	if !exists || strings.TrimSpace(raw) == "" {
		return fallback, nil
	}
	descriptor, err := strconv.Atoi(raw)
	if err != nil || descriptor < 3 {
		return nil, fmt.Errorf("daemon log descriptor %q is invalid", raw)
	}
	file := os.NewFile(uintptr(descriptor), "vm-daemon-log")
	if file == nil {
		return nil, fmt.Errorf("daemon log descriptor %d is unavailable", descriptor)
	}
	return file, nil
}

func Debug(ctx context.Context, message string, arguments ...any) {
	fromContext(ctx).DebugContext(ctx, message, arguments...)
}

func Info(ctx context.Context, message string, arguments ...any) {
	fromContext(ctx).InfoContext(ctx, message, arguments...)
}

func Warn(ctx context.Context, message string, arguments ...any) {
	fromContext(ctx).WarnContext(ctx, message, arguments...)
}

func Error(ctx context.Context, message string, arguments ...any) {
	fromContext(ctx).ErrorContext(ctx, message, arguments...)
}

func fromContext(ctx context.Context) *slog.Logger {
	if ctx != nil {
		if logger, ok := ctx.Value(loggerContextKey{}).(*slog.Logger); ok && logger != nil {
			return logger
		}
	}
	return slog.Default()
}

func ProcessIdentity(prefix string, pid int, startTime uint64, hostBootID string) []any {
	if prefix != "" && !strings.HasSuffix(prefix, "_") {
		prefix += "_"
	}
	return []any{
		prefix + "pid", pid,
		prefix + "process_start_time", startTime,
		prefix + "host_boot_id", hostBootID,
	}
}

func slogLevel(level Level) (slog.Level, error) {
	switch level {
	case LevelDebug:
		return slog.LevelDebug, nil
	case LevelInfo:
		return slog.LevelInfo, nil
	case LevelWarn:
		return slog.LevelWarn, nil
	case LevelError:
		return slog.LevelError, nil
	default:
		return 0, fmt.Errorf("unsupported log level %q", level)
	}
}
