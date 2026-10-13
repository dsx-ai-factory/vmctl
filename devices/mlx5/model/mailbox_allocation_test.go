// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/binary"
	"testing"
)

func TestMailboxSnapshotReuse(t *testing.T) {
	m, mem := newTestModel(t)
	var blocks []mailbox
	for _, count := range []int{1, 2, 128, 1, 2} {
		chain(mem, 0x8000, count*512, 0x42)
		read := func() {
			var status byte
			var err error
			blocks, status, err = m.mailboxes(&blocks, 0x8000, uint32(count*512), 0x42, 5)
			if err != nil || status != 0 || len(blocks) != count {
				t.Fatalf("read: blocks=%d status=%d err=%v", len(blocks), status, err)
			}
		}
		read()
		if a := testing.AllocsPerRun(100, read); a != 0 {
			t.Errorf("%d blocks: %g allocations", count, a)
		}
		mem.data[0x8000] = 0x73
		read()
		if blocks[0].data[0] != 0x73 {
			t.Fatal("stale mailbox data")
		}
		if count > 1 {
			binary.BigEndian.PutUint64(mem.data[0x8000+560:], 0x8000)
			_, status, err := m.mailboxes(&blocks, 0x8000, uint32(count*512), 0x42, 5)
			if err != nil || status != 0x10 {
				t.Fatalf("cycle accepted: %d %v", status, err)
			}
			chain(mem, 0x8000, count*512, 0x42)
			read()
		}
	}
}

func TestMailboxInputOutputSnapshotsStaySeparate(t *testing.T) {
	m, mem := newTestModel(t)
	chain(mem, 0x8000, 512, 0x42)
	mem.data[0x8000] = 0x71
	input, status, err := m.mailboxes(&m.commandInBlocks, 0x8000, 512, 0x42, 5)
	if err != nil || status != 0 {
		t.Fatalf("input: %d %v", status, err)
	}
	mem.data[0x8000] = 0x82
	output, status, err := m.mailboxes(&m.commandOutBlocks, 0x8000, 512, 0x42, 4)
	if err != nil || status != 0 {
		t.Fatalf("output: %d %v", status, err)
	}
	if input[0].data[0] != 0x71 || output[0].data[0] != 0x82 {
		t.Fatal("input/output snapshots alias")
	}
	output[0].data[0] = 0
	if input[0].data[0] != 0x71 {
		t.Fatal("output modification clobbered input")
	}
}
