// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package transport

import (
	"fmt"
	"math/rand"
	"testing"
)

func newTestRing(t *testing.T, size int) *sharedRing {
	t.Helper()
	mem := make([]byte, ringHeaderSize+size)
	resetSharedRing(mem)
	r, err := newSharedRing(mem)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestSharedRingBasicRoundTrip(t *testing.T) {
	r := newTestRing(t, 4096)
	messages := [][]byte{[]byte("a"), []byte("hello"), []byte(""), []byte("mlx5 frame payload")}
	for _, m := range messages {
		if !r.TryWrite(m) {
			t.Fatalf("write %q: unexpected false", m)
		}
	}
	for _, want := range messages {
		got, ok := r.TryRead()
		if !ok {
			t.Fatalf("read: expected a frame for %q", want)
		}
		if string(got) != string(want) {
			t.Fatalf("read: got %q, want %q", got, want)
		}
	}
	if _, ok := r.TryRead(); ok {
		t.Fatal("read: expected empty ring after draining all writes")
	}
}

func TestSharedRingFullReturnsFalseUntilDrained(t *testing.T) {
	// Capacity 32: header(4) + payload(24) = 28 fits once; a second write of
	// the same size needs 28 more, total 56 > 32, so it must report full.
	r := newTestRing(t, 32)
	payload := make([]byte, 24)
	if !r.TryWrite(payload) {
		t.Fatal("first write: expected success")
	}
	if r.TryWrite(payload) {
		t.Fatal("second write: expected false, ring should be full")
	}
	if _, ok := r.TryRead(); !ok {
		t.Fatal("read: expected the first frame")
	}
	if !r.TryWrite(payload) {
		t.Fatal("write after drain: expected success once space is free")
	}
}

// TestSharedRingWraparound forces the writer to wrap mid-stream, including
// the case where less than a 4-byte header's worth of space remains before
// the end of the buffer (the trickiest edge case in both TryWrite and
// TryRead: neither side can place or expect a marker in a gap too small to
// hold one).
func TestSharedRingWraparound(t *testing.T) {
	for capacity := 20; capacity < 40; capacity++ {
		t.Run("", func(t *testing.T) {
			r := newTestRing(t, capacity)
			var written, read [][]byte
			sizes := []int{5, 3, 7, 1, 6, 4, 2, 8, 5, 3}
			for i := 0; i < 400; i++ {
				size := sizes[i%len(sizes)]
				payload := make([]byte, size)
				for j := range payload {
					payload[j] = byte(i + j)
				}
				for !r.TryWrite(payload) {
					got, ok := r.TryRead()
					if !ok {
						t.Fatal("write blocked but nothing to drain")
					}
					read = append(read, append([]byte(nil), got...))
				}
				written = append(written, payload)
			}
			for {
				got, ok := r.TryRead()
				if !ok {
					break
				}
				read = append(read, append([]byte(nil), got...))
			}
			if len(read) != len(written) {
				t.Fatalf("capacity=%d: read %d frames, wrote %d", capacity, len(read), len(written))
			}
			for i := range written {
				if string(read[i]) != string(written[i]) {
					t.Fatalf("capacity=%d frame %d: got %x, want %x", capacity, i, read[i], written[i])
				}
			}
		})
	}
}

func TestSharedRingRandomizedSizes(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	r := newTestRing(t, 256)
	var written, read [][]byte
	for i := 0; i < 5000; i++ {
		if rng.Intn(2) == 0 || len(written) == len(read) {
			size := rng.Intn(64)
			payload := make([]byte, size)
			rng.Read(payload)
			if r.TryWrite(payload) {
				written = append(written, payload)
			}
		} else {
			if got, ok := r.TryRead(); ok {
				read = append(read, append([]byte(nil), got...))
			}
		}
	}
	for {
		got, ok := r.TryRead()
		if !ok {
			break
		}
		read = append(read, append([]byte(nil), got...))
	}
	if len(read) != len(written) {
		t.Fatalf("read %d frames, wrote %d", len(read), len(written))
	}
	for i := range written {
		if string(read[i]) != string(written[i]) {
			t.Fatalf("frame %d: got %x, want %x", i, read[i], written[i])
		}
	}
}

// TestSharedRingConcurrentProducerConsumer exercises the actual SPSC
// contract - one goroutine only ever writing, another only ever reading -
// under the race detector, matching how two real processes would drive
// this ring through the atomically-shared cursors.
func TestSharedRingConcurrentProducerConsumer(t *testing.T) {
	r := newTestRing(t, 512)
	const count = 20000
	errs := make(chan error, 2)

	go func() {
		rng := rand.New(rand.NewSource(2))
		for i := 0; i < count; i++ {
			size := rng.Intn(60) + 1
			payload := make([]byte, size)
			payload[0] = byte(i)
			for j := 1; j < size; j++ {
				payload[j] = byte(i + j)
			}
			for !r.TryWrite(payload) {
			}
		}
		errs <- nil
	}()
	go func() {
		for i := 0; i < count; i++ {
			var got []byte
			var ok bool
			for !ok {
				got, ok = r.TryRead()
			}
			if got[0] != byte(i) {
				errs <- fmt.Errorf("frame %d: got %x", i, got)
				return
			}
			for j := 1; j < len(got); j++ {
				if got[j] != byte(i+j) {
					errs <- fmt.Errorf("frame %d: got %x", i, got)
					return
				}
			}
		}
		errs <- nil
	}()
	for range 2 {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
}
