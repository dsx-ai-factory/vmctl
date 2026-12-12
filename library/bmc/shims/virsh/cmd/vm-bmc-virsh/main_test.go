// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package main

import (
	"errors"
	"os"
	"os/exec"
	"testing"
)

// runMainEnv makes the test binary run the shim's main with a command that
// fails, so the process writes one line to standard error and exits.
const runMainEnv = "VM_BMC_VIRSH_TEST_RUN_MAIN"

func TestMain(m *testing.M) {
	if os.Getenv(runMainEnv) != "" {
		os.Args = []string{os.Args[0], "not-a-command"}
		main()
	}
	os.Exit(m.Run())
}

func TestBrokenStandardErrorDoesNotEndTheProcessBySignal(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	// Nobody reads standard error: every write to it is a broken-pipe write.
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}
	command := exec.CommandContext(t.Context(), executable)
	command.Env = append(os.Environ(), runMainEnv+"=1")
	command.Stderr = writer
	runErr := command.Run()
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	var exit *exec.ExitError
	if !errors.As(runErr, &exit) {
		t.Fatalf("run error = %v, want an exit status", runErr)
	}
	// Without the ignored signal the process is killed and reports no exit
	// code (-1). With it the failed command exits 1 as usual.
	if code := exit.ExitCode(); code != 1 {
		t.Fatalf("exit code = %d (%v), want 1", code, runErr)
	}
}
