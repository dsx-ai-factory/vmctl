// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"testing"
)

func TestHWSStaticReparseOffsetAndInvalidModes(t *testing.T) {
	m, mem, link, sqn, old, table := offsetFixture(t)
	in := hwsRequest(0, hwsRTC, 0, 144)
	copy(in[16:], m.hwsLeaves[resourceKey{hwsRTC, old}].context[:])
	in[32] = 0x50
	rtc := mustCommand(t, m, 0xa00, in)
	mustCommand(t, m, 0x93c, rtcBind(0, table, 0, rtc))
	for _, mode := range []byte{0x51, 0x60, 0x70, 0x90, 0xd0} {
		bad := bytes.Clone(in)
		bad[32] = mode
		ownerStatus(t, m, 0xa00, bad, 16, 3)
	}
	postGTA(t, m, mem, sqn, offsetWQE(sqn, rtc, 0, 1, false))
	if mem.data[0x4003f] != 0 {
		t.Fatal("static RTC offset activation failed")
	}
	frame := ethernetFrame()
	if _, err := m.forwardSwitch(switchPacket{source: 0, frame: frame}); err != nil {
		t.Fatal(err)
	}
	if len(link.tx) != 1 || !bytes.Equal(frame, link.tx[0]) {
		t.Fatal("reparse changed bytes or selected wrong offset")
	}
	postGTA(t, m, mem, sqn, offsetWQE(sqn, rtc, 2, 1, true))
	if _, err := m.forwardSwitch(switchPacket{source: 0, frame: frame}); err != nil {
		t.Fatal(err)
	}
	if len(link.tx) != 1 {
		t.Fatal("deleted static RTC rule forwarded")
	}
}
