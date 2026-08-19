package cli

import (
	"fmt"
	"io"
	"sync"

	"github.com/awrenn/vm/internal/diagnostic"
)

type trackedWriter struct {
	mu      sync.Mutex
	writer  io.Writer
	failure error
}

func newTrackedWriter(writer io.Writer) *trackedWriter {
	return &trackedWriter{writer: writer}
}

func (w *trackedWriter) Write(data []byte) (int, error) {
	count, err := w.writer.Write(data)
	if err == nil && count != len(data) {
		err = io.ErrShortWrite
	}
	if err != nil {
		w.mu.Lock()
		if w.failure == nil {
			w.failure = err
		}
		w.mu.Unlock()
	}
	return count, err
}

func (w *trackedWriter) err() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.failure
}

func (w *trackedWriter) reset() {
	w.mu.Lock()
	w.failure = nil
	w.mu.Unlock()
}

func outputWriteError(stream string, cause error) error {
	return &diagnostic.Error{
		Code: diagnostic.CodeUnavailable, Summary: "command output could not be written",
		Fields: []diagnostic.Field{{Label: "stream", Value: stream}}, Cause: cause,
	}
}

func (c *CLI) writeStdout(format string, values ...any) error {
	if _, err := fmt.Fprintf(c.Stdout, format, values...); err != nil {
		return outputWriteError("standard output", err)
	}
	return nil
}

func (c *CLI) writeStderr(format string, values ...any) error {
	if _, err := fmt.Fprintf(c.Stderr, format, values...); err != nil {
		return outputWriteError("standard error", err)
	}
	return nil
}
