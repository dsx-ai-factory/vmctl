// Package qemuimg isolates qemu-img behavior behind a semantic interface.
// Callers describe disk transformations; only this package constructs
// qemu-img command lines.
package qemuimg

import (
	"context"
	"errors"
	"fmt"
	"time"
)

type Client interface {
	CreateOverlay(context.Context, OverlayRequest) error
	Convert(context.Context, ConvertRequest) error
}

type OverlayRequest struct {
	BackingPath   string
	BackingFormat string
	Destination   string
	Format        string
}

type ConvertRequest struct {
	Source      string
	Destination string
	Format      string
}

type Operation string

const (
	OperationCreateOverlay Operation = "qemu-img.create-overlay"
	OperationConvert       Operation = "qemu-img.convert"
)

var ErrNotInstalled = errors.New("qemu-img is not installed")

type CommandError struct {
	Operation  Operation
	Executable string
	Missing    bool
	Cause      error
}

func (e *CommandError) Error() string {
	return fmt.Sprintf("%s with %s: %v", e.Operation, e.Executable, e.Cause)
}

func (e *CommandError) Unwrap() error { return e.Cause }

func (e *CommandError) Is(target error) bool {
	return target == ErrNotInstalled && e.Missing || errors.Is(e.Cause, target)
}

type Action struct {
	Sequence  int
	Operation Operation
	Overlay   *OverlayRequest
	Convert   *ConvertRequest
	At        time.Time
}
