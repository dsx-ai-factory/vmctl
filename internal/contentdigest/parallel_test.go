// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package contentdigest

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"sync/atomic"
	"testing"
	"time"
)

func parallelPayload(size int) []byte {
	payload := make([]byte, size)
	value := uint64(88172645463325252)
	for i := range payload {
		value ^= value << 13
		value ^= value >> 7
		value ^= value << 17
		payload[i] = byte(value)
	}
	// Zero blocks inside and across batch boundaries must stay skipped.
	for _, block := range []int{0, 1, batchBlocks - 1, batchBlocks, 3*batchBlocks + 5} {
		if start := block * BlockSize; start+BlockSize <= len(payload) {
			clear(payload[start : start+BlockSize])
		}
	}
	return payload
}

func TestParallelCopyMatchesSequentialDigest(t *testing.T) {
	payload := parallelPayload(5*batchBlocks*BlockSize + 12345)
	want, err := Bytes(Nonzero, payload)
	if err != nil {
		t.Fatal(err)
	}
	for _, prefix := range []int{0, 1, 4096, BlockSize - 1, BlockSize} {
		w, err := New(Nonzero, int64(len(payload)))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(payload[:prefix]); err != nil {
			t.Fatal(err)
		}
		rest := payload[prefix:]
		if err := w.copyRange(t.Context(), bytes.NewReader(payload), int64(prefix), int64(len(rest))); err != nil {
			t.Fatalf("prefix %d: %v", prefix, err)
		}
		got, err := w.Sum()
		if err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Fatalf("prefix %d: digest %s, want %s", prefix, got, want)
		}
	}
}

func TestParallelFileDigestMatchesSequentialAcrossMisalignedExtents(t *testing.T) {
	size := int64(9 * batchBlocks * BlockSize)
	path := filepath.Join(t.TempDir(), "content")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	payload := parallelPayload(4 * batchBlocks * BlockSize)
	for _, offset := range []int64{4096, size - int64(len(payload)) - 8192} {
		if _, err := file.WriteAt(payload, offset); err != nil {
			t.Fatal(errors.Join(err, file.Close()))
		}
	}
	if err := file.Truncate(size); err != nil {
		t.Fatal(errors.Join(err, file.Close()))
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	dense, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want, err := Bytes(Nonzero, dense)
	if err != nil {
		t.Fatal(err)
	}
	gotSize, got, err := File(t.Context(), path, Nonzero)
	if err != nil {
		t.Fatal(err)
	}
	if gotSize != size || got != want {
		t.Fatalf("File() = %d, %s; want %d, %s", gotSize, got, size, want)
	}
}

type failingReaderAt struct {
	limit int64
	err   error
}

func (r failingReaderAt) ReadAt(p []byte, offset int64) (int, error) {
	if offset+int64(len(p)) > r.limit {
		return 0, r.err
	}
	clear(p)
	p[0] = 1
	return len(p), nil
}

func TestParallelCopyPropagatesReadErrorsAndCancellation(t *testing.T) {
	size := int64(8 * batchBlocks * BlockSize)
	readErr := errors.New("disk read failed")
	w, err := New(Nonzero, size)
	if err != nil {
		t.Fatal(err)
	}
	err = w.copyRange(t.Context(), failingReaderAt{limit: 3 * batchBlocks * BlockSize, err: readErr}, 0, size)
	if !errors.Is(err, readErr) {
		t.Fatalf("copyRange() error = %v, want %v", err, readErr)
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	w, err = New(Nonzero, size)
	if err != nil {
		t.Fatal(err)
	}
	err = w.copyRange(ctx, failingReaderAt{limit: size}, 0, size)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("copyRange() error = %v, want context cancellation", err)
	}
}

// concurrencyReaderAt reports the most overlapping ReadAt calls it observed.
type concurrencyReaderAt struct {
	active, peak atomic.Int64
}

func (r *concurrencyReaderAt) ReadAt(p []byte, _ int64) (int, error) {
	now := r.active.Add(1)
	defer r.active.Add(-1)
	for peak := r.peak.Load(); now > peak && !r.peak.CompareAndSwap(peak, now); peak = r.peak.Load() {
	}
	time.Sleep(20 * time.Millisecond)
	clear(p)
	p[0] = 1
	return len(p), nil
}

func TestParallelCopyNeverExceedsMaxHashWorkers(t *testing.T) {
	previous := runtime.GOMAXPROCS(2 * maxHashWorkers)
	t.Cleanup(func() { runtime.GOMAXPROCS(previous) })
	size := int64(4 * maxHashWorkers * batchBlocks * BlockSize)
	w, err := New(Nonzero, size)
	if err != nil {
		t.Fatal(err)
	}
	src := &concurrencyReaderAt{}
	if err := w.copyRange(t.Context(), src, 0, size); err != nil {
		t.Fatal(err)
	}
	if peak := src.peak.Load(); peak > maxHashWorkers {
		t.Fatalf("peak concurrent batches = %d, want at most %d", peak, maxHashWorkers)
	} else if peak < 2 {
		t.Fatalf("peak concurrent batches = %d, want parallel reads", peak)
	}
}

func TestParallelCopyReusesBatchBuffers(t *testing.T) {
	if raceEnabled {
		t.Skip("the race detector makes sync.Pool drop items")
	}
	// A collection would empty the pool and hide the reuse being asserted.
	defer debug.SetGCPercent(debug.SetGCPercent(-1))
	size := int64(2 * batchBlocks * BlockSize)
	src := failingReaderAt{limit: size}
	copyOnce := func() {
		w, err := New(Nonzero, size)
		if err != nil {
			t.Fatal(err)
		}
		if err := w.copyRange(t.Context(), src, 0, size); err != nil {
			t.Fatal(err)
		}
	}
	copyOnce()
	const calls = 8
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	for range calls {
		copyOnce()
	}
	runtime.ReadMemStats(&after)
	// Allocating fresh batches costs at least workers*4 MiB per call.
	if perCall := (after.TotalAlloc - before.TotalAlloc) / calls; perCall > batchBlocks*BlockSize/2 {
		t.Fatalf("copyRange allocated %d bytes per call, want pooled batch buffers to be reused", perCall)
	}
}

// fragmentedFile writes count data extents of extentSize bytes separated by
// holes, the shape of a sparse image with many large data runs.
func fragmentedFile(b *testing.B, count int, extentSize int64) string {
	b.Helper()
	path := filepath.Join(b.TempDir(), "content")
	file, err := os.Create(path)
	if err != nil {
		b.Fatal(err)
	}
	payload := parallelPayload(int(extentSize))
	const hole = 1 << 20
	for i := range count {
		if _, err := file.WriteAt(payload, int64(i)*(extentSize+hole)); err != nil {
			b.Fatal(errors.Join(err, file.Close()))
		}
	}
	if err := file.Truncate(int64(count) * (extentSize + hole)); err != nil {
		b.Fatal(errors.Join(err, file.Close()))
	}
	if err := file.Close(); err != nil {
		b.Fatal(err)
	}
	return path
}

func BenchmarkFileFragmentedExtents(b *testing.B) {
	const count, extentSize = 64, 8 << 20
	path := fragmentedFile(b, count, extentSize)
	b.SetBytes(count * extentSize)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if _, _, err := File(b.Context(), path, Nonzero); err != nil {
			b.Fatal(err)
		}
	}
}
