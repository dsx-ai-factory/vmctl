// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package logging

import (
	"bytes"
	"os"
	"strconv"
	"strings"
	"testing"
)

func TestNewFiltersDebugRecordsByConfiguredLevel(t *testing.T) {
	for _, testCase := range []struct {
		name      string
		level     Level
		wantDebug bool
	}{
		{name: "debug", level: LevelDebug, wantDebug: true},
		{name: "info", level: LevelInfo, wantDebug: false},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			var output bytes.Buffer
			logger, err := New(&output, testCase.level)
			if err != nil {
				t.Fatal(err)
			}
			logger.DebugContext(t.Context(), "runtime identity observed", "pid", 4242)
			contains := strings.Contains(output.String(), "runtime identity observed") && strings.Contains(output.String(), "pid=4242")
			if contains != testCase.wantDebug {
				t.Fatalf("debug output = %q, want enabled %t", output.String(), testCase.wantDebug)
			}
		})
	}
}

func TestParseLevelNormalizesAndRejectsUnsupportedValues(t *testing.T) {
	level, err := ParseLevel(" DEBUG ")
	if err != nil || level != LevelDebug {
		t.Fatalf("ParseLevel() = %q, %v", level, err)
	}
	if _, err := ParseLevel("trace"); err == nil {
		t.Fatal("ParseLevel(trace) succeeded")
	}
}

func TestWithLoggerSelectsContextScopedLevel(t *testing.T) {
	var output bytes.Buffer
	logger, err := New(&output, LevelDebug)
	if err != nil {
		t.Fatal(err)
	}
	Debug(WithLogger(t.Context(), logger), "scoped runtime identity", "pid", 4242)
	if !strings.Contains(output.String(), "scoped runtime identity") || !strings.Contains(output.String(), "pid=4242") {
		t.Fatalf("context logger output = %q", output.String())
	}
}

func TestWorkerOutputUsesManagedDescriptor(t *testing.T) {
	file, err := os.CreateTemp(t.TempDir(), "daemon-log-*")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := file.Close(); err != nil {
			t.Error(err)
		}
	}()
	output, err := WorkerOutput(nil, func(name string) (string, bool) {
		if name == DescriptorEnvironment {
			return fileDescriptor(file), true
		}
		return "", false
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := output.Write([]byte("worker debug\n")); err != nil {
		t.Fatal(err)
	}
	if _, err := file.Seek(0, 0); err != nil {
		t.Fatal(err)
	}
	contents, err := os.ReadFile(file.Name())
	if err != nil {
		t.Fatal(err)
	}
	if string(contents) != "worker debug\n" {
		t.Fatalf("descriptor output = %q", contents)
	}
}

func fileDescriptor(file *os.File) string {
	return strconv.Itoa(int(file.Fd()))
}
