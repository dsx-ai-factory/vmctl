// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"encoding/binary"
	"testing"
)

// Existing forwarding tests inspect a live reference without issuing a destroy:
// an accepted userspace destroy now retires the object and ends its use.
func assertDestroyReference(t *testing.T, m *Model, op uint16, in []byte) {
	t.Helper()
	uid := binary.BigEndian.Uint16(in[2:4])
	key := resourceKey{binary.BigEndian.Uint16(in[6:8]), binary.BigEndian.Uint32(in[8:12])}
	eligible := op == 0xa03 && key.kind != hwsARG && key.kind != hwsPattern && hwsLeafType(key.kind)
	if op == 0x931 {
		key = resourceKey{0x930, binary.BigEndian.Uint32(in[20:24])}
		table := m.tables[key.id]
		eligible = table != nil && table.rtc
	}
	if uid == 0 || uid == sharedSteeringUID || !eligible {
		ownerStatus(t, m, op, in, 16, 6)
		return
	}
	life := m.resourceLife[key]
	if life == nil || life.incoming == 0 {
		t.Fatalf("resource %#v has no recorded incoming reference", key)
	}
}

func TestResourceRetirementCapturedCycle(t *testing.T) {
	for _, order := range [][]string{{"table", "rtc", "stc"}, {"rtc", "stc", "table"}, {"stc", "table", "rtc"}, {"rtc", "table", "stc"}, {"table", "stc", "rtc"}, {"stc", "rtc", "table"}} {
		t.Run(order[0]+"-"+order[1], func(t *testing.T) {
			m, _ := sfManager(t)
			uid := steeringUID(t, m)
			in := rtcRequest(t, m, uid, 0xa)
			originalSTC := binary.BigEndian.Uint32(in[48:52])
			stcIn := hwsRequest(uid, hwsSTC, 0, 144)
			stcIn[12] = 1
			stcIn[33] = 0xa
			stc := mustCommand(t, m, 0xa00, stcIn)
			binary.BigEndian.PutUint32(in[48:52], stc)
			pd := binary.BigEndian.Uint32(in[32:36])
			rtc := mustCommand(t, m, 0xa00, in)
			tableIn := steeringRequest(uid, 64)
			tableIn[16], tableIn[26] = 4, 0x80
			table := mustCommand(t, m, 0x930, tableIn)
			mustCommand(t, m, 0x93c, rtcBind(uid, table, rtc, 0))
			mustCommand(t, m, 0xa01, stcModify(uid, stc, 0, 0x87, 3, table))
			pool := mustCommand(t, m, 0x939, counterPDRequest(uid, pd, 15))
			mustCommand(t, m, 0xa01, stcModify(uid, stc, 1, 0x14, 0, pool))
			// Keep a separate live zero-reference object; it must not be collected.
			other := mustCommand(t, m, 0xa00, hwsRequest(uid, hwsSTC, 0, 144))
			delTable := steeringRequest(uid, 64)
			delTable[16] = 4
			binary.BigEndian.PutUint32(delTable[20:], table)
			for _, name := range order {
				switch name {
				case "table":
					mustCommand(t, m, 0x931, delTable)
				case "rtc":
					mustCommand(t, m, 0xa03, hwsRequest(uid, hwsRTC, rtc, 16))
				case "stc":
					mustCommand(t, m, 0xa03, hwsRequest(uid, hwsSTC, stc, 16))
				}
			}
			if len(m.retiredSlots) != 0 {
				t.Fatalf("cycle retained %d slots", len(m.retiredSlots))
			}
			if m.hwsLeaves[resourceKey{hwsSTC, other}] == nil {
				t.Fatal("collected live unreferenced target")
			}
			release := steeringRequest(uid, 16)
			binary.BigEndian.PutUint32(release[8:], pool)
			mustCommand(t, m, 0x93a, release)
			for _, ref := range []resourceKey{{hwsSTC, other}, {hwsSTC, originalSTC}, {hwsSTE, binary.BigEndian.Uint32(in[52:56])}, {hwsDefiner, binary.BigEndian.Uint32(in[44:48])}} {
				mustCommand(t, m, 0xa03, hwsRequest(uid, ref.kind, ref.id, 16))
			}
			binary.BigEndian.PutUint32(release[8:], pd)
			mustCommand(t, m, 0x801, release)
			close := make([]byte, 16)
			binary.BigEndian.PutUint16(close[10:], uid)
			mustCommand(t, m, 0xa06, close)
			nextUID := steeringUID(t, m)
			nextPD := mustCommand(t, m, 0x800, steeringRequest(nextUID, 16))
			mustCommand(t, m, 0x939, counterPDRequest(nextUID, nextPD, 15))
		})
	}
}

func TestResourceRetirementPreservesIDsAndRejectsNewReferences(t *testing.T) {
	m, _ := sfManager(t)
	uid := steeringUID(t, m)
	in := rtcRequest(t, m, uid, 0xa)
	stc := binary.BigEndian.Uint32(in[48:52])
	rtc := mustCommand(t, m, 0xa00, in)
	secondRTC := mustCommand(t, m, 0xa00, in)
	foreign := steeringUID(t, m)
	ownerStatus(t, m, 0xa03, hwsRequest(foreign, hwsSTC, stc, 16), 16, 3)
	mustCommand(t, m, 0xa03, hwsRequest(uid, hwsSTC, stc, 16))
	if !m.resourceRetired(resourceKey{hwsSTC, stc}) {
		t.Fatal("referenced STC was reclaimed")
	}
	ownerStatus(t, m, 0xa03, hwsRequest(uid, hwsSTC, stc, 16), 16, 5)
	ownerStatus(t, m, 0xa00, in, 16, 3)
	replacement := mustCommand(t, m, 0xa00, hwsRequest(uid, hwsSTC, 0, 144))
	if replacement == stc {
		t.Fatal("reused retired ID")
	}
	mustCommand(t, m, 0xa03, hwsRequest(uid, hwsRTC, rtc, 16))
	if !m.resourceRetired(resourceKey{hwsSTC, stc}) {
		t.Fatal("shared target reclaimed before its final referrer")
	}
	mustCommand(t, m, 0xa03, hwsRequest(uid, hwsRTC, secondRTC, 16))
	if m.resourceRetired(resourceKey{hwsSTC, stc}) {
		t.Fatal("unreferenced retired STC not collected")
	}
	reused := mustCommand(t, m, 0xa00, hwsRequest(uid, hwsSTC, 0, 144))
	if reused != stc {
		t.Fatalf("ID not reusable after reclamation: %d != %d", reused, stc)
	}
}

func assertIncomingReference(t *testing.T, m *Model, key resourceKey) {
	t.Helper()
	if life := m.resourceLife[key]; life == nil || life.incoming == 0 {
		t.Fatalf("missing incoming reference: %#v", key)
	}
}

func TestHairpinRetirementCancelsQueuedWorkAndCollectsCycle(t *testing.T) {
	for _, sqFirst := range []bool{true, false} {
		m, _ := sfManager(t)
		uid := steeringUID(t, m)
		sq, rq := makeHairpinPair(t, m, uid, 16, 10)
		if _, err := m.dispatchReceive(m.objects[resourceKey{0x908, rq}], ethernetFrame(), 0, 0, packetMatch(ethernetFrame()), 0); err != nil {
			t.Fatal(err)
		}
		if sqFirst {
			mustCommand(t, m, 0x906, resourceIn(uid, sq))
			mustCommand(t, m, 0x90a, resourceIn(uid, rq))
		} else {
			mustCommand(t, m, 0x90a, resourceIn(uid, rq))
			mustCommand(t, m, 0x906, resourceIn(uid, sq))
		}
		if len(m.retiredSlots) != 0 {
			t.Fatal("hairpin cycle retained")
		}
		if err := m.HandleEvents(); err != nil {
			t.Fatal(err)
		}
		if m.switchDepth != 0 {
			t.Fatal("retired queue retained packet work")
		}
		ns, nr := makeHairpinPair(t, m, uid, 16, 10)
		if ns != sq || nr != rq {
			t.Fatal("hairpin IDs not reclaimed")
		}
	}
}

func TestRetiredSteeringResourcesStopPacketExecution(t *testing.T) {
	for _, kind := range []uint16{0x930, hwsRTC, hwsSTC} {
		m, mem, link, uid, uar, sq, rtc, table, root, group := userEntryFixture(t)
		frame := ethernetFrame()
		userPostGTA(t, m, mem, uar, sq, gtaWQE(sq, rtc, 0, false, frame))
		mustCommand(t, m, 0x936, entryJump(0, root, group, table))
		if _, err := m.forwardSwitch(switchPacket{source: 0, frame: frame}); err != nil {
			t.Fatal(err)
		}
		if len(link.tx) != 1 {
			t.Fatal("fixture did not forward")
		}
		switch kind {
		case 0x930:
			in := steeringRequest(uid, 64)
			in[16] = 4
			binary.BigEndian.PutUint32(in[20:], table)
			mustCommand(t, m, 0x931, in)
		case hwsRTC:
			mustCommand(t, m, 0xa03, hwsRequest(uid, hwsRTC, rtc, 16))
		case hwsSTC:
			id := binary.BigEndian.Uint32(m.hwsLeaves[resourceKey{hwsRTC, rtc}].context[32:36])
			mustCommand(t, m, 0xa03, hwsRequest(uid, hwsSTC, id, 16))
		}
		if _, err := m.forwardSwitch(switchPacket{source: 0, frame: frame}); err != nil {
			t.Fatal(err)
		}
		if len(link.tx) != 1 {
			t.Fatalf("retired %#x still forwarded", kind)
		}
	}
}

func TestUARRetiresBeforeLastQueueDuringCrashCleanup(t *testing.T) {
	m, mem, uid, uar, cq, sq, _ := devxQueueFixture(t)
	mustCommand(t, m, 0x803, resourceIn(uid, uar))
	if !m.resourceRetired(resourceKey{0x802, uar}) {
		t.Fatal("UAR reclaimed before its queues")
	}
	mem.data[0x50003] = 0
	binary.BigEndian.PutUint32(mem.data[0x50004:], sq<<8|1)
	mem.data[0x5000b] = 8
	binary.BigEndian.PutUint32(mem.data[0x31004:], 1)
	ringOwnedSQ(t, m, uar, sq)
	if m.cqs[cq].producer != 0 {
		t.Fatal("retired UAR accepted doorbell")
	}
	other := mustCommand(t, m, 0x802, steeringRequest(uid, 16))
	if other == uar {
		t.Fatal("retired UAR reused")
	}
	mustCommand(t, m, 0x906, resourceIn(uid, sq))
	if !m.resourceRetired(resourceKey{0x802, uar}) {
		t.Fatal("CQ reference was lost")
	}
	mustCommand(t, m, 0x401, resourceIn(uid, cq))
	if m.resourceRetired(resourceKey{0x802, uar}) {
		t.Fatal("UAR not reclaimed after final CQ")
	}
	if next := mustCommand(t, m, 0x802, steeringRequest(uid, 16)); next != uar {
		t.Fatal("UAR not reusable")
	}
}
