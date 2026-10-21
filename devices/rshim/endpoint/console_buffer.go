// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package endpoint

import "sync"

// consoleBuffer retains the newest 64 KiB regardless of UART read boundaries.
// Frames already removed by sendHost remain immutable, including while a
// partially transmitted frame waits for space in the host FIFO.
type consoleBuffer struct {
	mu    sync.Mutex
	data  [64 << 10]byte
	head  int
	size  int
	ready chan struct{}
}

func newConsoleBuffer() *consoleBuffer {
	return &consoleBuffer{ready: make(chan struct{}, 1)}
}

func (b *consoleBuffer) signal() {
	select {
	case b.ready <- struct{}{}:
	default:
	}
}

func (b *consoleBuffer) write(data []byte) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	dropped := max(0, b.size+len(data)-len(b.data))
	if len(data) >= len(b.data) {
		copy(b.data[:], data[len(data)-len(b.data):])
		b.head, b.size = 0, len(b.data)
	} else {
		b.head = (b.head + dropped) % len(b.data)
		b.size -= dropped
		tail := (b.head + b.size) % len(b.data)
		n := copy(b.data[tail:], data)
		copy(b.data[:], data[n:])
		b.size += len(data)
	}
	if b.size > 0 {
		b.signal()
	}
	return dropped
}

func (b *consoleBuffer) read() []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	output := make([]byte, min(1024, b.size))
	n := copy(output, b.data[b.head:])
	copy(output[n:], b.data[:])
	b.head = (b.head + len(output)) % len(b.data)
	b.size -= len(output)
	if b.size > 0 {
		b.signal()
	}
	return output
}
