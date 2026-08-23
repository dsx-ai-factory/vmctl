package packer

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"sort"

	"github.com/awrenn/vm/internal/action"
	"github.com/awrenn/vm/internal/subprocess"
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
	return &CommandError{
		Stage: stage, Executable: "packer",
		Missing: errors.Is(err, exec.ErrNotFound) || errors.Is(err, os.ErrNotExist),
		Cause:   err,
	}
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
