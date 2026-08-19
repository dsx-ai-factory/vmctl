package acl

import (
	"context"
	"fmt"
	"io"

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
}

var _ Client = (*Live)(nil)

func NewLive(stdout, stderr io.Writer) *Live {
	return &Live{stdout: stdout, stderr: stderr, runner: liveRunner{}}
}

func (c *Live) GrantReadWrite(ctx context.Context, userID int, paths []string) error {
	arguments := append([]string{"-m", fmt.Sprintf("u:%d:rw", userID)}, paths...)
	runner := c.runner
	if runner == nil {
		runner = liveRunner{}
	}
	err := runner.Run(ctx, subprocess.Spec{
		Operation: "grant VM device access", Executable: "setfacl", Arguments: arguments,
		Stdout: c.stdout, Stderr: c.stderr,
	})
	if err != nil {
		return &Error{Operation: OperationGrantReadWrite, Cause: err}
	}
	return nil
}
