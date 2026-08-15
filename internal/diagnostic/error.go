package diagnostic

import (
	"errors"
	"reflect"
	"strings"
)

// Code is a stable, machine-comparable classification for an error. It is not
// rendered in the default human-readable message.
type Code string

const (
	CodeInvalidInput Code = "invalid_input"
	CodeNotFound     Code = "not_found"
	CodeConflict     Code = "conflict"
	CodePermission   Code = "permission_denied"
	CodeUnavailable  Code = "unavailable"
	CodeTimeout      Code = "timeout"
	CodeCorrupt      Code = "corrupt"
	CodeInternal     Code = "internal"
)

// Field is one line of structured context in a human-readable error.
type Field struct {
	Label string
	Value string
	Lines []string
}

// Error carries a user-facing message while retaining its underlying cause.
// Error intentionally does not render Cause; callers may inspect it with
// errors.Is/errors.As, and a future debug renderer may expose it explicitly.
type Error struct {
	Code    Code
	Summary string
	Fields  []Field
	Hint    string
	Cause   error
	Related []error
}

type debugArtifact interface {
	DebugLogPath() string
	DebugLogProblem() string
}

func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	var message strings.Builder
	message.WriteString(e.Summary)
	for _, field := range e.Fields {
		writeField(&message, field)
	}
	if artifact := findDebugArtifact(e.Cause, e.Related); artifact != nil {
		if path := artifact.DebugLogPath(); path != "" {
			writeField(&message, Field{Label: "debug log", Value: path})
		} else if problem := artifact.DebugLogProblem(); problem != "" {
			writeField(&message, Field{Label: "debug log failure", Value: problem})
		}
	}
	if e.Hint != "" {
		message.WriteString("\n  hint: ")
		message.WriteString(e.Hint)
	}
	return message.String()
}

func writeField(message *strings.Builder, field Field) {
	if field.Label == "" || (field.Value == "" && len(field.Lines) == 0) {
		return
	}
	message.WriteString("\n  ")
	message.WriteString(field.Label)
	message.WriteString(":")
	if field.Value != "" {
		message.WriteString(" ")
		message.WriteString(field.Value)
	}
	for _, line := range field.Lines {
		if line == "" {
			continue
		}
		message.WriteString("\n    ")
		message.WriteString(line)
	}
}

func findDebugArtifact(cause error, related []error) debugArtifact {
	var artifact debugArtifact
	if errors.As(cause, &artifact) {
		return artifact
	}
	for _, err := range related {
		if errors.As(err, &artifact) {
			return artifact
		}
	}
	return nil
}

func (e *Error) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

func (e *Error) Is(target error) bool {
	for _, related := range e.Related {
		if errors.Is(related, target) {
			return true
		}
	}
	return false
}

func (e *Error) As(target any) bool {
	value := reflect.ValueOf(target)
	if value.Kind() != reflect.Pointer || value.IsNil() {
		return false
	}
	for _, related := range e.Related {
		if errors.As(related, target) {
			return true
		}
	}
	return false
}

func IsCode(err error, code Code) bool {
	if err == nil {
		return false
	}
	if structured, ok := err.(*Error); ok && structured.Code == code {
		return true
	}
	if structured, ok := err.(*Error); ok {
		if IsCode(structured.Cause, code) {
			return true
		}
		for _, related := range structured.Related {
			if IsCode(related, code) {
				return true
			}
		}
		return false
	}
	if wrapped, ok := err.(interface{ Unwrap() error }); ok {
		return IsCode(wrapped.Unwrap(), code)
	}
	return false
}
