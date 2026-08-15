package diagnostic

import "strings"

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
}

func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	var message strings.Builder
	message.WriteString(e.Summary)
	for _, field := range e.Fields {
		if field.Label == "" || field.Value == "" {
			continue
		}
		message.WriteString("\n  ")
		message.WriteString(field.Label)
		message.WriteString(": ")
		message.WriteString(field.Value)
	}
	if e.Hint != "" {
		message.WriteString("\n  hint: ")
		message.WriteString(e.Hint)
	}
	return message.String()
}

func (e *Error) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

func IsCode(err error, code Code) bool {
	for err != nil {
		if structured, ok := err.(*Error); ok && structured.Code == code {
			return true
		}
		type unwrapper interface{ Unwrap() error }
		wrapped, ok := err.(unwrapper)
		if !ok {
			return false
		}
		err = wrapped.Unwrap()
	}
	return false
}
