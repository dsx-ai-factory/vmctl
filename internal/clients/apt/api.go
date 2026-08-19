// Package apt isolates Debian package administration behind semantic methods.
package apt

import (
	"context"
	"fmt"
	"time"
)

type Client interface {
	Available() bool
	Update(context.Context) error
	Install(context.Context, []string) error
}

type Operation string

const (
	OperationUpdate  Operation = "apt.update"
	OperationInstall Operation = "apt.install"
)

type Action struct {
	Sequence  int
	Operation Operation
	Packages  []string
	At        time.Time
}

type Error struct {
	Operation Operation
	Cause     error
}

func (e *Error) Error() string { return fmt.Sprintf("%s: %v", e.Operation, e.Cause) }
func (e *Error) Unwrap() error { return e.Cause }
