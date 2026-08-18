package apparmor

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
	_, err := lookup("apparmor_parser")
	return err == nil
}

func (c *Live) Reload(ctx context.Context, profile string) error {
	runner := c.runner
	if runner == nil {
		runner = liveRunner{}
	}
	err := runner.Run(ctx, subprocess.Spec{
		Operation: "reload AppArmor profile", Executable: "apparmor_parser",
		Arguments: []string{"-r", profile}, Stdout: c.stdout, Stderr: c.stderr,
	})
	if err != nil {
		return &Error{Operation: OperationReload, Cause: err}
	}
	return nil
}
