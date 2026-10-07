// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package commandcapture

import (
	"errors"
	"sync"
	"testing"
)

func TestFullBuffersAndFailure(t *testing.T) {
	c, err := Start()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Stop()
	input, output := make([]byte, 1024), make([]byte, 2048)
	input[1000], output[2000] = 7, 9
	finish := Begin("dpu", 42, input, len(output))
	input[1000] = 0
	finish(output, errors.New("DMA failed"))
	output[2000] = 0
	s := c.Stop()
	r := s.Records[0]
	if r.Request[1000] != 7 || r.Response[2000] != 9 || r.Error != "DMA failed" || r.VHCA != 42 || !r.Completed || r.OutputSize != 2048 {
		t.Fatalf("capture lost payload or metadata: %+v", r)
	}
	if s.InFlight != 0 || s.Dropped != 0 {
		t.Fatal(s)
	}
}

func TestBoundsAndLateCompletion(t *testing.T) {
	c, err := Start()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Stop()
	if f := Begin("dpu", 0, nil, MaxBytes+1); f != nil {
		t.Fatal("accepted oversized command")
	}
	finish := Begin("dpu", 0, []byte{1}, 1)
	s := c.Stop()
	finish([]byte{2}, nil)
	if s.Dropped != 1 || s.InFlight != 1 || s.Records[0].Completed {
		t.Fatal(s)
	}
	if Begin("dpu", 0, nil, 0) != nil {
		t.Fatal("capture still enabled")
	}
}

func TestConcurrentAndExclusive(t *testing.T) {
	c, err := Start()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Stop()
	if _, err := Start(); !errors.Is(err, ErrBusy) {
		t.Fatalf("got %v", err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				f := Begin("dpu", 0, []byte{1}, 1)
				if f != nil {
					f([]byte{0}, nil)
				}
			}
		}()
	}
	wg.Wait()
	s := c.Stop()
	if len(s.Records) != 2000 || s.InFlight != 0 || s.Dropped != 0 {
		t.Fatalf("records=%d pending=%d dropped=%d", len(s.Records), s.InFlight, s.Dropped)
	}
}

func TestRecordLimit(t *testing.T) {
	c, err := Start()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Stop()
	for i := 0; i < MaxRecords+1; i++ {
		if f := Begin("dpu", 0, nil, 0); f != nil {
			f(nil, nil)
		}
	}
	s := c.Stop()
	if len(s.Records) != MaxRecords || s.Dropped != 1 {
		t.Fatalf("records=%d dropped=%d", len(s.Records), s.Dropped)
	}
}
