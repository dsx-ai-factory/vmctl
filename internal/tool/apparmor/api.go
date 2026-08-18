// Package apparmor isolates AppArmor profile administration behind a semantic
// interface.
package apparmor

import (
	"context"
	"fmt"
	"time"
)

type Client interface {
	Available() bool
	Reload(context.Context, string) error
}

type Operation string

const OperationReload Operation = "apparmor.reload"

type Action struct {
	Sequence  int
	Operation Operation
	Profile   string
	At        time.Time
}

type Error struct {
	Operation Operation
	Cause     error
}

func (e *Error) Error() string { return fmt.Sprintf("%s: %v", e.Operation, e.Cause) }
func (e *Error) Unwrap() error { return e.Cause }
