// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package asynclog provides bounded, nonblocking admission to a log writer.
package asynclog

import (
	"io"
	"log"
	"sync"
	"sync/atomic"
)

// Writer copies formatted records before returning; callers may reuse buffers.
// Queue overflow drops records rather than blocking device callbacks. Close
// drains accepted records and closes the destination. It is safe to repeat.
type Writer struct {
	mu       sync.RWMutex
	closed   bool
	queue    chan []byte
	done     chan struct{}
	sink     io.WriteCloser
	dropped  atomic.Uint64
	failures atomic.Uint64
	closeErr error
}

func New(sink io.WriteCloser, capacity int) *Writer {
	w := &Writer{queue: make(chan []byte, capacity), done: make(chan struct{}), sink: sink}
	go w.run()
	return w
}
func (w *Writer) Write(p []byte) (int, error) {
	w.mu.RLock()
	defer w.mu.RUnlock()
	if w.closed {
		w.dropped.Add(1)
		return len(p), nil
	}
	select {
	case w.queue <- append([]byte(nil), p...):
	default:
		w.dropped.Add(1)
	}
	return len(p), nil
}
func (w *Writer) run() {
	defer close(w.done)
	for p := range w.queue {
		n, err := w.sink.Write(p)
		if err == nil && n != len(p) {
			err = io.ErrShortWrite
		}
		if err != nil {
			w.failures.Add(1)
			// This is recoverable: discard this record and attempt the next write.
			log.Printf("warning: device trace write failed: %v", err)
		}
	}
	w.closeErr = w.sink.Close()
}
func (w *Writer) Close() error {
	w.mu.Lock()
	if !w.closed {
		w.closed = true
		close(w.queue)
	}
	w.mu.Unlock()
	<-w.done
	return w.closeErr
}
func (w *Writer) Statistics() map[string]uint64 {
	return map[string]uint64{"queue_full_or_closed_drops": w.dropped.Load(), "write_failures": w.failures.Load(), "queue_depth": uint64(len(w.queue))}
}
