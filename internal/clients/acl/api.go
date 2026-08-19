// Package acl isolates filesystem ACL administration behind a semantic
// interface.
package acl

import (
	"context"
	"fmt"
	"time"
)

type Client interface {
	GrantReadWrite(context.Context, int, []string) error
}

type Operation string

const OperationGrantReadWrite Operation = "acl.grant-read-write"

type Action struct {
	Sequence  int
	Operation Operation
	UserID    int
	Paths     []string
	At        time.Time
}

type Error struct {
	Operation Operation
	Cause     error
}

func (e *Error) Error() string { return fmt.Sprintf("%s: %v", e.Operation, e.Cause) }
func (e *Error) Unwrap() error { return e.Cause }
