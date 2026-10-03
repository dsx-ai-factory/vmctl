// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"encoding/binary"
	"os"
	"testing"
)

func TestHWSSteCapturedEncapContinuation(t *testing.T) {
	requests, err := os.ReadFile("testdata/ste-allocation-prefix-67.bin")
	if err != nil {
		t.Fatal(err)
	}
	if len(requests) != 69*144 {
		t.Fatal("captured allocation count changed")
	}
	m, _ := sfManager(t)
	owners := []uint16{steeringUID(t, m), steeringUID(t, m)}
	total := 0
	for i := 0; i < 69; i++ {
		in := requests[i*144 : (i+1)*144]
		binary.BigEndian.PutUint16(in[2:], owners[i%2])
		id := mustCommand(t, m, 0xa00, in)
		count := uint32(1) << in[12]
		if id%count != 0 {
			t.Fatal("unaligned captured allocation")
		}
		total += int(count)
	}
	if total != 139338 || len(m.hwsLeaves) != total {
		t.Fatal("captured continuation lacks actual slot backing")
	}
}
