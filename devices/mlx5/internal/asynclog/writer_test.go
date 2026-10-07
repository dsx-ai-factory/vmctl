// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package asynclog

import (
	"bytes"
	"io"
	"sync"
	"testing"
)

type gatedSink struct {
	bytes.Buffer
	entered chan struct{}
	release chan struct{}
	writes  int
}

func (s *gatedSink) Write(p []byte) (int, error) {
	s.writes++
	if s.writes == 1 {
		close(s.entered)
		<-s.release
	}
	return s.Buffer.Write(p)
}
func (*gatedSink) Close() error { return nil }
func TestNonblockingCopyOverflowAndDrain(t *testing.T) {
	s := &gatedSink{entered: make(chan struct{}), release: make(chan struct{})}
	w := New(s, 1)
	write := func(p []byte) {
		t.Helper()
		if _, err := w.Write(p); err != nil {
			t.Fatal(err)
		}
	}
	p := []byte("first")
	write(p)
	<-s.entered
	p[0] = 'X'
	write([]byte("second"))
	write([]byte("dropped"))
	if w.Statistics()["queue_full_or_closed_drops"] != 1 {
		t.Fatal(w.Statistics())
	}
	close(s.release)
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if s.String() != "firstsecond" {
		t.Fatal(s.String())
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	write([]byte("after-close"))
	if w.Statistics()["queue_full_or_closed_drops"] != 2 {
		t.Fatal(w.Statistics())
	}
}

type shortSink struct{}

func (shortSink) Write([]byte) (int, error) { return 0, nil }
func (shortSink) Close() error              { return io.ErrClosedPipe }
func TestFailuresReported(t *testing.T) {
	w := New(shortSink{}, 1)
	if _, err := w.Write([]byte("x")); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != io.ErrClosedPipe {
		t.Fatal(err)
	}
	if w.Statistics()["write_failures"] != 1 {
		t.Fatal(w.Statistics())
	}
}

type discardSink struct{}

func (discardSink) Write(p []byte) (int, error) { return len(p), nil }
func (discardSink) Close() error                { return nil }
func BenchmarkAdmission(b *testing.B) {
	w := New(discardSink{}, 4096)
	b.Cleanup(func() {
		if err := w.Close(); err != nil {
			b.Error(err)
		}
	})
	p := bytes.Repeat([]byte("x"), 256)
	b.ReportAllocs()
	for b.Loop() {
		if _, err := w.Write(p); err != nil {
			b.Fatal(err)
		}
	}
}

func TestConcurrentCloseAndWrite(t *testing.T) {
	w := New(discardSink{}, 16)
	var group sync.WaitGroup
	for i := 0; i < 8; i++ {
		group.Add(1)
		go func() {
			defer group.Done()
			for j := 0; j < 100; j++ {
				if _, err := w.Write([]byte("record")); err != nil {
					t.Error(err)
				}
			}
		}()
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	group.Wait()
}
