// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package packer

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"

	"github.com/nvidia-dev/vmctl/internal/action"
	"github.com/nvidia-dev/vmctl/internal/subprocess"
)

type commandRunner interface {
	Run(context.Context, subprocess.Spec) error
}

type liveRunner struct{}

func (liveRunner) Run(ctx context.Context, spec subprocess.Spec) error {
	return subprocess.Run(ctx, spec)
}

type Live struct {
	stdout io.Writer
	stderr io.Writer
	runner commandRunner
}

var _ Client = (*Live)(nil)

func NewLive(stdout, stderr io.Writer) *Live {
	return &Live{stdout: stdout, stderr: stderr, runner: liveRunner{}}
}

func (c *Live) Inspect(ctx context.Context, request InspectRequest) (Recipe, error) {
	var output bytes.Buffer
	stderr := c.stderr
	if stderr == nil {
		stderr = os.Stderr
	}
	err := c.commandRunner().Run(ctx, subprocess.Spec{
		Operation: "packer inspect", Executable: "packer",
		Arguments: []string{"inspect", "-machine-readable", Entrypoint},
		Directory: request.Directory, Stdout: &output, Stderr: stderr,
	})
	if err != nil {
		return Recipe{}, commandError(StageInspect, err)
	}
	return parseInspection(output.String())
}

func (c *Live) Build(ctx context.Context, request BuildRequest) (Artifact, error) {
	environment := packerEnvironment(request.Variables)
	if err := c.run(ctx, request.Directory, environment, StageInitialize, "init", Entrypoint); err != nil {
		return Artifact{}, err
	}
	if err := c.run(ctx, request.Directory, environment, StageBuild, "build", "-force", Entrypoint); err != nil {
		return Artifact{}, err
	}
	return ReadManifest(request.Directory)
}

func (c *Live) run(ctx context.Context, directory string, environment []string, stage Stage, arguments ...string) error {
	stdout, stderr := c.stdout, c.stderr
	if stdout == nil {
		stdout = os.Stdout
	}
	if stderr == nil {
		stderr = os.Stderr
	}
	description := "build VM image with Packer"
	if stage == StageInitialize {
		description = "initialize Packer build"
	}
	err := action.Do(ctx, description, func() error {
		return c.commandRunner().Run(ctx, subprocess.Spec{
			Operation: "packer " + arguments[0], Executable: "packer", Arguments: arguments,
			Directory: directory, Environment: environment, Stdout: stdout, Stderr: stderr,
		})
	})
	if err == nil {
		return nil
	}
	return commandError(stage, err)
}

func commandError(stage Stage, err error) error {
	return &CommandError{Stage: stage, Executable: "packer", Missing: errors.Is(err, exec.ErrNotFound) || errors.Is(err, os.ErrNotExist), Cause: err}
}

func (c *Live) commandRunner() commandRunner {
	if c.runner == nil {
		c.runner = liveRunner{}
	}
	return c.runner
}

func packerEnvironment(variables map[string]string) []string {
	keys := make([]string, 0, len(variables))
	for key := range variables {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	result := make([]string, 0, len(keys))
	for _, key := range keys {
		result = append(result, "PKR_VAR_"+key+"="+variables[key])
	}
	return result
}

func parseInspection(output string) (Recipe, error) {
	var parent string
	found := false
	observedUI := false
	for _, record := range strings.Split(output, "\n") {
		payload, ok := inspectionPayload(record)
		if !ok {
			continue
		}
		observedUI = true
		for _, line := range strings.Split(payload, "\n") {
			name, value, ok := strings.Cut(strings.TrimSpace(line), ":")
			if !ok || strings.TrimSpace(name) != "local.vm_from" {
				continue
			}
			if found {
				return Recipe{}, &RecipeError{Problem: RecipeInvalidParent, Field: "local.vm_from", Cause: errors.New("field appeared more than once")}
			}
			found = true
			value = strings.TrimSpace(value)
			decoded, err := strconv.Unquote(value)
			if err != nil || strings.TrimSpace(decoded) == "" || decoded != strings.TrimSpace(decoded) {
				return Recipe{}, &RecipeError{Problem: RecipeInvalidParent, Field: "local.vm_from", Cause: err}
			}
			parent = decoded
		}
	}
	if !observedUI {
		return Recipe{}, &RecipeError{Problem: RecipeMalformedOutput, Cause: errors.New("packer inspect returned no recognized UI records")}
	}
	return Recipe{Parent: parent}, nil
}

func inspectionPayload(record string) (string, bool) {
	parts := strings.SplitN(strings.TrimSpace(record), ",", 5)
	if len(parts) != 5 || parts[2] != "ui" || (parts[3] != "say" && parts[3] != "message") {
		return "", false
	}
	payload := strings.NewReplacer("%!(PACKER_COMMA)", ",", `\n`, "\n", `\r`, "\r").Replace(parts[4])
	return payload, true
}
