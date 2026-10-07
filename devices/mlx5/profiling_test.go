// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mlx5_test

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nvidia-dev/vmctl/internal/subprocess"
)

// Use the same c-shared artifact and native entry points as QEMU. Profiling a
// Go test executable alone cannot validate SIGPROF ownership in a C process.
func testNativeProfiling(t *testing.T, library, config string) {
	t.Helper()
	directory := t.TempDir()
	data, err := os.ReadFile(config)
	if err != nil {
		t.Fatal(err)
	}
	var launch map[string]any
	if err := json.Unmarshal(data, &launch); err != nil {
		t.Fatal(err)
	}
	launch["parameters"] = map[string]string{"profiling": "true"}
	data, err = json.Marshal(launch)
	if err != nil {
		t.Fatal(err)
	}
	config = filepath.Join(directory, "profile-launch.json")
	if err := os.WriteFile(config, data, 0600); err != nil {
		t.Fatal(err)
	}
	probe := filepath.Join(directory, "profiling-probe")
	if err := subprocess.Run(t.Context(), subprocess.Spec{Operation: "compile mlx5 profiling probe", Executable: "cc",
		Arguments: []string{"-Wall", "-Wextra", "-Werror", "-o", probe, "testdata/profiling.c", "-ldl"}, CaptureOutput: true}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	input, commands := io.Pipe()
	output, logs := io.Pipe()
	finished := make(chan struct{})
	var commandErr error
	go func() {
		defer close(finished)
		commandErr = subprocess.Run(ctx, subprocess.Spec{Operation: "exercise mlx5 shared library profiling", Executable: probe,
			Arguments: []string{library, config}, Stdin: input, Stdout: logs, Stderr: logs})
		commandErr = errors.Join(commandErr, logs.Close(), input.Close())
	}()
	t.Cleanup(func() {
		cancel()
		// Unblock subprocess output copying even if a failed assertion stopped
		// consuming the probe's stdout/stderr before it exited.
		if err := output.Close(); err != nil {
			t.Error(err)
		}
		if err := commands.Close(); err != nil {
			t.Error(err)
		}
		<-finished
		if commandErr != nil {
			t.Error(commandErr)
		}
	})
	lines := make(chan string)
	go func() {
		defer close(lines)
		scanner := bufio.NewScanner(output)
		for scanner.Scan() {
			select {
			case lines <- scanner.Text():
			case <-ctx.Done():
				return
			}
		}
		if err := scanner.Err(); err != nil && ctx.Err() == nil {
			t.Errorf("read profiling probe: %v", err)
		}
	}()
	next := func() string {
		t.Helper()
		select {
		case line, ok := <-lines:
			if !ok {
				t.Fatal("profiling probe exited early")
			}
			return line
		case <-ctx.Done():
			t.Fatal(ctx.Err())
			return ""
		}
	}
	send := func(command string) {
		t.Helper()
		if _, err := fmt.Fprintln(commands, command); err != nil {
			t.Fatal(err)
		}
	}
	var url string
	ready, addresses := false, 0
	for !ready || addresses < 2 {
		line := next()
		// Child stdout and stderr are copied independently by os/exec.
		if line == "ready" {
			ready = true
			continue
		}
		_, address, found := strings.Cut(line, " url=")
		if !found || !strings.HasPrefix(address, "http://127.0.0.1:") || url != "" && url != address {
			t.Fatalf("attachments did not share a profiler: %q", line)
		}
		url = address
		addresses++
	}
	client := &http.Client{Timeout: 10 * time.Second}
	get := func(path string) []byte {
		t.Helper()
		response, err := client.Get(url + path)
		if err != nil {
			t.Fatal(err)
		}
		data, readErr := io.ReadAll(response.Body)
		if err := errors.Join(readErr, response.Body.Close()); err != nil {
			t.Fatal(err)
		}
		if response.StatusCode != http.StatusOK {
			t.Fatalf("profile response: %d %s", response.StatusCode, data)
		}
		return data
	}

	var observations []struct {
		Attachment string
		Groups     map[string]map[string]uint64
	}
	if err := json.Unmarshal(get("/debug/mlx5/stats"), &observations); err != nil {
		t.Fatal(err)
	}
	if len(observations) != 2 {
		t.Fatalf("native attachments missing statistics: %v", observations)
	}
	for _, observation := range observations {
		if len(observation.Groups) == 0 {
			t.Fatalf("native attachment has no counter groups: %v", observation)
		}
	}
	send("1")
	if line := next(); line != "one-closed" {
		t.Fatal(line)
	}
	get("/debug/pprof/heap")
	send("w")
	data = get("/debug/pprof/profile?seconds=2")
	profile := filepath.Join(directory, "cpu.pprof")
	if err := os.WriteFile(profile, data, 0600); err != nil {
		t.Fatal(err)
	}
	top, err := subprocess.Output(t.Context(), subprocess.Spec{Operation: "inspect mlx5 CPU samples", Executable: "go",
		Arguments: []string{"tool", "pprof", "-top", "-nodecount=0", "-nodefraction=0", profile}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(top), "mlx5/model.") {
		t.Fatalf("shared-library profile has no symbolized device samples:\n%s", top)
	}
	t.Logf("shared-library CPU samples:\n%s", top)
	if line := next(); line != "work-done" {
		t.Fatal(line)
	}
	send("s")
	if line := next(); line != "signal-restored" {
		t.Fatal(line)
	}
	send("2")
	if line := next(); line != "all-closed" {
		t.Fatal(line)
	}
	response, err := client.Get(url + "/debug/pprof/heap")
	if err == nil {
		if closeErr := response.Body.Close(); closeErr != nil {
			t.Error(closeErr)
		}
		t.Fatal("native close left profiling listener open")
	}
	send("q")
	if err := commands.Close(); err != nil {
		t.Fatal(err)
	}
	<-finished
}
