package qemuimg

import (
	"context"
	"errors"
	"os"
	"os/exec"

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
	runner commandRunner
}

var _ Client = (*Live)(nil)

func NewLive() *Live { return &Live{runner: liveRunner{}} }

func (c *Live) CreateOverlay(ctx context.Context, request OverlayRequest) error {
	return c.run(ctx, OperationCreateOverlay, []string{
		"create", "-f", request.Format, "-F", request.BackingFormat,
		"-b", request.BackingPath, request.Destination,
	})
}

func (c *Live) Convert(ctx context.Context, request ConvertRequest) error {
	return c.run(ctx, OperationConvert, []string{
		"convert", "-O", request.Format, request.Source, request.Destination,
	})
}

func (c *Live) run(ctx context.Context, operation Operation, arguments []string) error {
	err := action.Do(ctx, operationDescription(operation), func() error {
		return c.commandRunner().Run(ctx, subprocess.Spec{
			Operation: operationName(operation), Executable: "qemu-img", Arguments: arguments,
		})
	})
	if err == nil {
		return nil
	}
	return &CommandError{
		Operation: operation, Executable: "qemu-img",
		Missing: errors.Is(err, exec.ErrNotFound) || errors.Is(err, os.ErrNotExist),
		Cause:   err,
	}
}

func operationDescription(operation Operation) string {
	switch operation {
	case OperationCreateOverlay:
		return "create QEMU image overlay"
	case OperationConvert:
		return "convert QEMU image"
	default:
		return "run mutating QEMU image command"
	}
}

func (c *Live) commandRunner() commandRunner {
	if c.runner == nil {
		c.runner = liveRunner{}
	}
	return c.runner
}

func operationName(operation Operation) string {
	switch operation {
	case OperationCreateOverlay:
		return "qemu-img create"
	case OperationConvert:
		return "qemu-img convert"
	default:
		return "qemu-img command"
	}
}
