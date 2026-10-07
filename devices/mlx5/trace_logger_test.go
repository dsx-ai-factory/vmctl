// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package mlx5

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTraceLoggerCreatesMissingDirectory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "missing", "trace")
	logger, err := traceLoggerAt(dir, "dpu")
	if err != nil {
		t.Fatal(err)
	}
	if logger == nil {
		t.Fatal("trace logger disabled with a valid missing directory")
	}
	logger.Print("resource trace ready")
	if err := logger.Writer().(io.Closer).Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "mlx5-trace-dpu.log")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "resource trace ready") {
		t.Fatal(string(data))
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("trace mode %o", info.Mode().Perm())
	}
}

func TestLogLevelValidation(t *testing.T) {
	for _, value := range []string{"", "off", "error", "debug"} {
		level, err := parseLogLevel(value)
		if err != nil {
			t.Fatal(err)
		}
		if value == "" && level != "off" {
			t.Fatal(level)
		}
	}
	_, err := parseLogLevel("verbose")
	const want = "mlx5 log level is invalid\n  log level: verbose\n  hint: set parameters.log_level to off, error, or debug"
	if err == nil || err.Error() != want {
		t.Fatalf("error=%v", err)
	}
}

func TestTraceLoggerReportsUnusableDirectory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if logger, err := traceLoggerAt(filepath.Join(path, "logs"), "dpu"); logger != nil || err == nil {
		t.Fatalf("logger=%v error=%v", logger, err)
	}
}
