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

type relatedError struct {
	primary error
	related []error
}

func (e *relatedError) Error() string { return e.primary.Error() }

func (e *relatedError) Unwrap() []error {
	causes := make([]error, 0, 1+len(e.related))
	causes = append(causes, e.primary)
	return append(causes, e.related...)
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
	if wrapped, ok := err.(interface{ Unwrap() []error }); ok {
		for _, cause := range wrapped.Unwrap() {
			if IsCode(cause, code) {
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

// Primary returns the first structured diagnostic on the primary error path.
// For multi-cause errors the first cause is the primary failure; later causes
// are cleanup or rollback failures and must not replace the user-facing error.
func Primary(err error) *Error {
	for err != nil {
		if structured, ok := err.(*Error); ok {
			return structured
		}
		if wrapped, ok := err.(interface{ Unwrap() []error }); ok {
			causes := wrapped.Unwrap()
			if len(causes) == 0 {
				return nil
			}
			err = causes[0]
			continue
		}
		if wrapped, ok := err.(interface{ Unwrap() error }); ok {
			err = wrapped.Unwrap()
			continue
		}
		return nil
	}
	return nil
}

// IsPrimary reports whether target matches the primary error path. Unlike
// errors.Is, it does not allow a cleanup or rollback cause in a multi-cause
// error to change classification of the operation that actually failed.
func IsPrimary(err, target error) bool {
	for err != nil {
		value := reflect.ValueOf(err)
		if value.IsValid() && value.Type().Comparable() && err == target {
			return true
		}
		if wrapped, ok := err.(interface{ Unwrap() []error }); ok {
			causes := wrapped.Unwrap()
			if len(causes) == 0 {
				return false
			}
			err = causes[0]
			continue
		}
		if matcher, ok := err.(interface{ Is(error) bool }); ok && matcher.Is(target) {
			return true
		}
		if wrapped, ok := err.(interface{ Unwrap() error }); ok {
			err = wrapped.Unwrap()
			continue
		}
		return false
	}
	return false
}

// WithRelated preserves a primary error while attaching cleanup or rollback
// failures for errors.Is/errors.As traversal. Structured diagnostics retain
// their user-facing message and classification.
func WithRelated(primary error, related ...error) error {
	if primary == nil {
		return nil
	}
	filtered := make([]error, 0, len(related))
	for _, err := range related {
		if err != nil {
			filtered = append(filtered, err)
		}
	}
	if len(filtered) == 0 {
		return primary
	}
	if structured, ok := primary.(*Error); ok {
		copy := *structured
		copy.Related = append(append([]error(nil), structured.Related...), filtered...)
		return &copy
	}
	return &relatedError{primary: primary, related: filtered}
}
