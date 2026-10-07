// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package commandcapture records bounded, opt-in firmware dispatch windows.
package commandcapture

import (
	"bytes"
	"errors"
	"sync"
	"sync/atomic"
	"time"
)

var active atomic.Pointer[Capture]
var ErrBusy = errors.New("a firmware command capture is already active")

const MaxRecords = 10000
const MaxBytes = 32 << 20

type Record struct {
	Sequence   uint64    `json:"sequence"`
	Attachment string    `json:"attachment"`
	VHCA       uint32    `json:"vhca"`
	Started    time.Time `json:"started"`
	DurationNS int64     `json:"duration_ns"`
	Request    []byte    `json:"request"`
	Response   []byte    `json:"response"`
	OutputSize int       `json:"output_size"`
	Error      string    `json:"error,omitempty"`
	Completed  bool      `json:"completed"`
}

type Snapshot struct {
	Version  int       `json:"version"`
	Started  time.Time `json:"started"`
	Ended    time.Time `json:"ended"`
	Dropped  uint64    `json:"dropped"`
	InFlight uint64    `json:"in_flight"`
	Records  []Record  `json:"records"`
}

type Capture struct {
	mu       sync.Mutex
	started  time.Time
	ended    time.Time
	records  []Record
	bytes    int
	sequence uint64
	dropped  uint64
}

func Start() (*Capture, error) {
	c := &Capture{started: time.Now()}
	if !active.CompareAndSwap(nil, c) {
		return nil, ErrBusy
	}
	return c, nil
}

// Begin copies inputs before dispatch can mutate them. Disabled capture performs
// only an atomic load. Buffer space is reserved for the entire response too.
func Begin(attachment string, vhca uint32, input []byte, outputSize int) func([]byte, error) {
	c := active.Load()
	if c == nil {
		return nil
	}
	started := time.Now()
	c.mu.Lock()
	if !c.ended.IsZero() {
		c.mu.Unlock()
		return nil
	}
	c.sequence++
	if outputSize < 0 || len(c.records) >= MaxRecords || len(input) > MaxBytes-c.bytes || outputSize > MaxBytes-c.bytes-len(input) {
		c.dropped++
		c.mu.Unlock()
		return nil
	}
	c.bytes += len(input) + outputSize
	index := len(c.records)
	c.records = append(c.records, Record{Sequence: c.sequence, Attachment: attachment, VHCA: vhca, Started: started, Request: bytes.Clone(input), OutputSize: outputSize})
	c.mu.Unlock()
	return func(output []byte, err error) {
		elapsed := time.Since(started)
		c.mu.Lock()
		defer c.mu.Unlock()
		if !c.ended.IsZero() {
			return
		}
		r := &c.records[index]
		if r.Completed {
			return
		}
		if len(output) != outputSize {
			c.dropped++
			return
		}
		r.Response = bytes.Clone(output)
		r.DurationNS = elapsed.Nanoseconds()
		if err != nil {
			r.Error = err.Error()
		}
		r.Completed = true
	}
}

// Stop freezes even unfinished records. Late completions cannot mutate output.
func (c *Capture) Stop() Snapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ended.IsZero() {
		c.ended = time.Now()
	}
	active.CompareAndSwap(c, nil)
	s := Snapshot{Version: 1, Started: c.started, Ended: c.ended, Dropped: c.dropped, Records: c.records}
	for _, r := range c.records {
		if !r.Completed {
			s.InFlight++
		}
	}
	return s
}
