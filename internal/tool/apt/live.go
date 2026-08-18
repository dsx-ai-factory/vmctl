package apt

import (
	"context"
	"io"
	"os/exec"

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
	stdout, stderr io.Writer
	runner         commandRunner
	lookPath       func(string) (string, error)
}

var _ Client = (*Live)(nil)

func NewLive(stdout, stderr io.Writer) *Live {
	return &Live{stdout: stdout, stderr: stderr, runner: liveRunner{}, lookPath: exec.LookPath}
}

func (c *Live) Available() bool {
	lookup := c.lookPath
	if lookup == nil {
		lookup = exec.LookPath
	}
	_, err := lookup("apt-get")
	return err == nil
}

func (c *Live) Update(ctx context.Context) error {
	return c.run(ctx, OperationUpdate, "update host package metadata", "update")
}

func (c *Live) Install(ctx context.Context, packages []string) error {
	arguments := append([]string{"install", "-y"}, packages...)
	return c.run(ctx, OperationInstall, "install host dependencies", arguments...)
}

func (c *Live) run(ctx context.Context, semantic Operation, operation string, arguments ...string) error {
	runner := c.runner
	if runner == nil {
		runner = liveRunner{}
	}
	err := runner.Run(ctx, subprocess.Spec{
		Operation: operation, Executable: "apt-get", Arguments: arguments,
		Stdout: c.stdout, Stderr: c.stderr,
	})
	if err != nil {
		return &Error{Operation: semantic, Cause: err}
	}
	return nil
}
