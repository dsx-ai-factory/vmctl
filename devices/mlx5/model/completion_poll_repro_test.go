// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/binary"
	"testing"
	"time"
)

// Exercise real sends and CQ production, rather than injecting a full-CQ state.
// The fifth send is already doorbelled when the polling consumer frees its CQ.
func TestSendResumesAfterPollingCompletionConsumer(t *testing.T) {
	for _, wake := range []string{"consumer_only", "timer_wakeup", "cq_arm_control", "sq_doorbell_control"} {
		t.Run(wake, func(t *testing.T) {
			m, mem, link := packetFixture(t)
			t.Cleanup(m.Reset)
			wakeups := make(completionWakeups, 16)
			if wake == "timer_wakeup" {
				m.SetNotifier(wakeups)
			}
			frame := ethernetFrame()
			copy(mem.data[0x60000:], frame)
			post := func(index uint32) {
				wqe := mem.data[0x50000+(index%4)*64:][:64]
				clear(wqe)
				binary.BigEndian.PutUint32(wqe, index<<8|0x0a)
				binary.BigEndian.PutUint32(wqe[4:], 1<<8|3)
				wqe[11] = 8
				binary.BigEndian.PutUint32(wqe[32:], uint32(len(frame)))
				binary.BigEndian.PutUint32(wqe[36:], 0x144)
				binary.BigEndian.PutUint64(wqe[40:], 0x60000)
				binary.BigEndian.PutUint32(mem.data[0x30014:], index+1)
				ringSend(t, m, 1)
				if err := m.HandleEvents(); err != nil {
					t.Fatal(err)
				}
			}
			for i := uint32(0); i < 4; i++ {
				post(i)
			}
			if len(link.tx) != 4 || m.cqs[1].producer != 4 {
				t.Fatalf("failed to fill CQ through transmission: packets=%d producer=%d", len(link.tx), m.cqs[1].producer)
			}
			post(4)
			sq := m.objects[resourceKey{0x904, 1}]
			if len(link.tx) != 4 || sq.consumer != 4 || sq.wait != waitCompletion {
				t.Fatalf("fifth send did not block on CQ: packets=%d consumer=%d wait=%d", len(link.tx), sq.consumer, sq.wait)
			}
			for len(wakeups) > 0 {
				<-wakeups
			}
			// Polling software acknowledges all four CQEs through guest RAM.
			binary.BigEndian.PutUint32(mem.data[0x30000:], 4)
			available, err := m.cqAvailable(1)
			if err != nil {
				t.Fatal(err)
			}
			if !available {
				t.Fatal("consumer update did not free CQ capacity")
			}
			switch wake {
			case "timer_wakeup":
				select {
				case <-wakeups:
				case <-time.After(time.Second):
					t.Fatal("blocked send did not request a retry")
				}
			case "cq_arm_control":
				var arm [8]byte
				binary.BigEndian.PutUint32(arm[:], 4)
				binary.BigEndian.PutUint32(arm[4:], 1)
				if err := m.Write(0x2020, binary.LittleEndian.Uint64(arm[:]), 8); err != nil {
					t.Fatal(err)
				}
			case "sq_doorbell_control":
				ringSend(t, m, 1)
			}
			for range 10 {
				if err := m.HandleEvents(); err != nil {
					t.Fatal(err)
				}
			}
			if len(link.tx) != 5 || sq.consumer != 5 || m.cqs[1].producer != 5 {
				t.Fatalf("send stalled despite free CQ: packets=%d SQ consumer=%d CQ producer=%d CQ consumer=4 blocked=%d", len(link.tx), sq.consumer, m.cqs[1].producer, len(m.blocked))
			}
		})
	}
}

// A buffered notifier models the frontend event wakeup without touching model state.
type completionWakeups chan struct{}

func (n completionWakeups) Notify() {
	select {
	case n <- struct{}{}:
	default:
	}
}
