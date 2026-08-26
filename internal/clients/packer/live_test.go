// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package packer

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/nvidia-dev/vmctl/internal/subprocess"
)

type recordingRunner struct {
	specs  []subprocess.Spec
	errAt  int
	err    error
	output string
}

func (r *recordingRunner) Run(_ context.Context, spec subprocess.Spec) error {
	r.specs = append(r.specs, spec)
	if r.errAt == len(r.specs) {
		return r.err
	}
	if r.output != "" && spec.Stdout != nil {
		_, _ = io.WriteString(spec.Stdout, r.output)
	}
	return nil
}

func TestLiveInspectsRecipeParent(t *testing.T) {
	directory := t.TempDir()
	var stderr bytes.Buffer
	runner := &recordingRunner{output: `1000,,ui,say,Packer Inspect: HCL2 mode\n\n> local-variables:\n\n  local.vm_from: "library/ubuntu-26.04-amd64"` + "\n"}
	recipe, err := (&Live{stderr: &stderr, runner: runner}).Inspect(t.Context(), InspectRequest{Directory: directory})
	if err != nil {
		t.Fatal(err)
	}
	if recipe.Parent != "library/ubuntu-26.04-amd64" {
		t.Fatalf("recipe = %#v", recipe)
	}
	if len(runner.specs) != 1 {
		t.Fatalf("specs = %#v", runner.specs)
	}
	spec := runner.specs[0]
	if spec.Operation != "packer inspect" || spec.Executable != "packer" || !reflect.DeepEqual(spec.Arguments, []string{"inspect", "-machine-readable", Entrypoint}) || spec.Directory != directory || spec.Stderr != &stderr {
		t.Fatalf("spec = %#v", spec)
	}
}

func TestInspectionTreatsMissingParentAsScratchRecipe(t *testing.T) {
	recipe, err := parseInspection("1000,,ui,say,Packer Inspect: HCL2 mode\n")
	if err != nil || recipe.Parent != "" {
		t.Fatalf("recipe = %#v, %v", recipe, err)
	}
}

func TestInspectionRejectsUnrecognizedMachineOutput(t *testing.T) {
	_, err := parseInspection("1000,,future,record\n")
	var recipe *RecipeError
	if !errors.As(err, &recipe) || recipe.Problem != RecipeMalformedOutput {
		t.Fatalf("error = %v", err)
	}
}

func TestInspectionRejectsNonliteralOrRepeatedParent(t *testing.T) {
	for name, output := range map[string]string{
		"nonliteral": "1000,,ui,say,local.vm_from: local.other\n",
		"empty":      "1000,,ui,say,local.vm_from: \"\"\n",
		"whitespace": "1000,,ui,say,local.vm_from: \" library/base \"\n",
		"repeated":   `1000,,ui,say,local.vm_from: "base/one"\nlocal.vm_from: "base/two"` + "\n",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := parseInspection(output)
			var recipe *RecipeError
			if !errors.As(err, &recipe) || recipe.Problem != RecipeInvalidParent {
				t.Fatalf("error = %v", err)
			}
		})
	}
}

func TestLiveClassifiesInspectStage(t *testing.T) {
	cause := errors.New("template rejected")
	_, err := (&Live{runner: &recordingRunner{errAt: 1, err: cause}}).Inspect(t.Context(), InspectRequest{Directory: t.TempDir()})
	var command *CommandError
	if !errors.As(err, &command) || command.Stage != StageInspect || !errors.Is(err, cause) {
		t.Fatalf("error = %v, command = %#v", err, command)
	}
}

func TestLiveBuildsExactCommandsAndEnvironment(t *testing.T) {
	directory := t.TempDir()
	if err := os.WriteFile(filepath.Join(directory, ManifestName), []byte(`{"last_run_uuid":"run","builds":[{"packer_run_uuid":"run","custom_data":{"vm.disk_path":"disk.qcow2"}}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	runner := &recordingRunner{}
	client := &Live{stdout: &stdout, stderr: &stderr, runner: runner}
	artifact, err := client.Build(t.Context(), BuildRequest{Directory: directory, Variables: map[string]string{"z": "last", "a": "first"}})
	if err != nil {
		t.Fatal(err)
	}
	want := []subprocess.Spec{
		{Operation: "packer init", Executable: "packer", Arguments: []string{"init", Entrypoint}, Directory: directory, Environment: []string{"PKR_VAR_a=first", "PKR_VAR_z=last"}, Stdout: &stdout, Stderr: &stderr},
		{Operation: "packer build", Executable: "packer", Arguments: []string{"build", "-force", Entrypoint}, Directory: directory, Environment: []string{"PKR_VAR_a=first", "PKR_VAR_z=last"}, Stdout: &stdout, Stderr: &stderr},
	}
	if !reflect.DeepEqual(runner.specs, want) {
		t.Fatalf("specs = %#v, want %#v", runner.specs, want)
	}
	if artifact.DiskPath != filepath.Join(directory, "disk.qcow2") {
		t.Fatalf("artifact = %#v", artifact)
	}
}

func TestLiveClassifiesBuildStage(t *testing.T) {
	cause := errors.New("template rejected")
	runner := &recordingRunner{errAt: 2, err: cause}
	_, err := (&Live{runner: runner}).Build(t.Context(), BuildRequest{Directory: t.TempDir()})
	var command *CommandError
	if !errors.As(err, &command) || command.Stage != StageBuild || !errors.Is(err, cause) {
		t.Fatalf("error = %v, command = %#v", err, command)
	}
}

func TestLiveClassifiesMissingExecutableAndPreservesDebugArtifact(t *testing.T) {
	directory := t.TempDir()
	debugDirectory := filepath.Join(t.TempDir(), "debug")
	t.Setenv(subprocess.DebugDirectoryEnvironment, debugDirectory)
	t.Setenv("PATH", t.TempDir())
	_, err := NewLive(nil, nil).Build(t.Context(), BuildRequest{Directory: directory})
	if !errors.Is(err, ErrNotInstalled) {
		t.Fatalf("error = %v, want ErrNotInstalled", err)
	}
	var failure *subprocess.Failure
	if !errors.As(err, &failure) || failure.LogPath == "" {
		t.Fatalf("error = %v, failure = %#v", err, failure)
	}
	data, readErr := os.ReadFile(failure.LogPath)
	if readErr != nil || !strings.Contains(string(data), "operation: packer init") || strings.Contains(string(data), "PKR_VAR_") {
		t.Fatalf("debug log = %q, %v", data, readErr)
	}
}
