// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"testing"
	"time"
)

func bootBytes(words ...uint64) []byte {
	data := make([]byte, len(words)*8)
	for i, word := range words {
		binary.LittleEndian.PutUint64(data[i*8:], word)
	}
	return data
}

func TestBootDMAQueueRetainsLegacyCapacityAndWraps(t *testing.T) {
	b := New("mixed/host")
	for round := range 3 {
		var want []uint64
		// Occupy every DMA slot, interleaved with all legacy FIFO words.
		for i := range BootWords {
			word := uint64(round*1000 + i)
			write(t, b, BootFIFOData, word)
			want = append(want, word)
			if i%DMAQueueChunks == 0 && i/DMAQueueChunks < DMAQueueChunks {
				data := bootBytes(word+10000, word+20000)
				if err := b.SendBootDMA(b.Session(), data); err != nil {
					t.Fatal(err)
				}
				want = append(want, word+10000, word+20000)
			}
		}
		if got := read(t, b, BootFIFOCount); got != BootWords {
			t.Fatalf("legacy capacity=%d", got)
		}
		if err := b.Write(BootFIFOData, 0, 8); !errors.Is(err, ErrFull) {
			t.Fatal(err)
		}
		if available, err := b.BootDMAAvailable(b.Session()); available || err != nil {
			t.Fatalf("DMA capacity=%t %v", available, err)
		}
		if err := b.SendBootDMA(b.Session(), bootBytes(999)); !errors.Is(err, ErrFull) {
			t.Fatal(err)
		}
		// Odd buffer sizes cannot split a word or reorder the next segment.
		var got []uint64
		var data [25]byte
		for {
			n, err := b.ReceiveBootBytes(b.Session(), data[:])
			if err != nil {
				t.Fatal(err)
			}
			if n == 0 {
				break
			}
			if n%8 != 0 || n > 24 {
				t.Fatalf("drain size=%d", n)
			}
			for i := 0; i < n; i += 8 {
				got = append(got, binary.LittleEndian.Uint64(data[i:]))
			}
		}
		if !slices.Equal(got, want) {
			t.Fatalf("mixed stream mismatch round %d", round)
		}
		if read(t, b, BootFIFOCount) != 0 {
			t.Fatal("legacy words retained after drain")
		}
	}
}

func TestBootDMAQueueBoundedChunksAndReset(t *testing.T) {
	b := New("bounded/host")
	for range DMAQueueChunks {
		if err := b.SendBootDMA(b.Session(), make([]byte, DMAMaxChunk)); err != nil {
			t.Fatal(err)
		}
	}
	if err := b.SendBootDMA(b.Session(), bootBytes(1)); !errors.Is(err, ErrFull) {
		t.Fatal(err)
	}
	for range BootWords {
		write(t, b, BootFIFOData, 1)
	}
	old := b.Session()
	b.Disconnect()
	if n, err := b.ReceiveBootBytes(old, make([]byte, 8)); n != 0 || !errors.Is(err, ErrStale) {
		t.Fatalf("old session=%d %v", n, err)
	}
	if n, err := b.ReceiveBootBytes(b.Session(), make([]byte, 8)); n != 0 || err != nil {
		t.Fatalf("reset retained bytes=%d %v", n, err)
	}
	if read(t, b, BootFIFOCount) != 0 {
		t.Fatal("reset retained legacy count")
	}
	if available, err := b.BootDMAAvailable(b.Session()); !available || err != nil {
		t.Fatalf("reset retained DMA capacity=%t %v", available, err)
	}
	for _, data := range [][]byte{nil, make([]byte, 7), make([]byte, DMAMaxChunk+8)} {
		if err := b.SendBootDMA(b.Session(), data); !errors.Is(err, ErrAccess) {
			t.Fatal(err)
		}
	}
}

func TestBootDMAQueueConcurrentProducerConsumer(t *testing.T) {
	b := New("concurrent/host")
	session := b.Session()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	const chunks = 256
	done := make(chan error, 1)
	go func() {
		var data [24]byte
		for received := 0; received < chunks; {
			if err := ctx.Err(); err != nil {
				done <- err
				return
			}
			n, err := b.ReceiveBootBytes(session, data[:])
			if err != nil {
				done <- err
				return
			}
			for i := 0; i < n; i += 8 {
				if word := binary.LittleEndian.Uint64(data[i:]); word != uint64(received) {
					done <- fmt.Errorf("word %d=%d", received, word)
					return
				}
				received++
			}
			runtime.Gosched()
		}
		done <- nil
	}()
	for i := range chunks {
		data := bootBytes(uint64(i))
		for {
			if err := ctx.Err(); err != nil {
				t.Fatal(err)
			}
			err := b.SendBootDMA(session, data)
			if err == nil {
				break
			}
			if !errors.Is(err, ErrFull) {
				t.Fatal(err)
			}
			runtime.Gosched()
		}
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
