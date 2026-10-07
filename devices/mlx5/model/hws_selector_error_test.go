// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
)

func TestGTASelectorDiagnosticPreservesCause(t *testing.T) {
	m, _, _, sq, rtc, _ := gtaFixture(t)
	r := m.hwsLeaves[resourceKey{hwsRTC, rtc}]
	did := binary.BigEndian.Uint32(r.context[28:32])
	def := m.hwsLeaves[resourceKey{hwsDefiner, did}]
	def.context[34] = 10 // Masked tag byte16 selects unsupported parser byte40.
	_, err := m.prepareGTA(m.objects[resourceKey{0x904, sq}], gtaWQE(sq, rtc, 0, false, ethernetFrame()))
	var d *diagnostic.Error
	if !errors.As(err, &d) {
		t.Fatalf("missing structured cause: %v", err)
	}
	for _, want := range []string{"selector tag byte: 16", "parser byte offset: 40", "selector mask: 0xff", "definer descriptor:", "definer=", "RTC descriptor:", "WQE control and actions:"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("missing %q: %v", want, err)
		}
	}
}

func TestSelectTagExactDiagnostics(t *testing.T) {
	m, _ := sfManager(t)
	type diagnosticCase struct {
		name   string
		def    *hwsLeaf
		match  [512]byte
		detail string
	}
	cases := []diagnosticCase{
		{name: "missing", detail: "  rejected condition: definer missing"},
	}
	jumbo := &hwsLeaf{owner: 7}
	jumbo.context[84] = 0x80
	cases = append(cases, diagnosticCase{name: "jumbo", def: jumbo, detail: "  rejected condition: jumbo tag mask is unsupported\n  owner UID: 7\n  jumbo mask: 800000000000000000000000\n  expected jumbo mask: 000000000000000000000000"})
	for _, c := range []struct {
		name      string
		src, mask byte
		port      uint16
		detail    string
	}{
		{"unknown byte", 40, 0xff, 0, "  rejected condition: parser field or mask is unsupported\n  owner UID: 7\n  selector tag byte: 24\n  parser byte offset: 40\n  selector mask: 0xff\n  supported mask: 0x00"},
		{"unsupported bits", 8, 0xff, 0, "  rejected condition: parser field or mask is unsupported\n  owner UID: 7\n  selector tag byte: 24\n  parser byte offset: 8\n  selector mask: 0xff\n  supported mask: 0x10"},
		{"unmapped source", 114, 0xff, 0xdead, "  rejected condition: source vport has no GVMI mapping\n  owner UID: 7\n  source vport: 57005\n  selector tag byte: 24\n  parser byte offset: 114\n  selector mask: 0xff"},
	} {
		def := &hwsLeaf{owner: 7}
		def.context[52], def.context[120] = c.src, c.mask
		var match [512]byte
		set(match[64:], "fte_match_set_misc", "source_port", uint64(c.port))
		cases = append(cases, diagnosticCase{c.name, def, match, c.detail})
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := m.selectTag(c.def, c.match)
			want := "mlx5 selector validation failed\n" + c.detail
			if c.def != nil {
				want += fmt.Sprintf("\n  definer descriptor: %x", c.def.context[:])
			}
			if err == nil || err.Error() != want {
				t.Fatalf("got %v\nwant %s", err, want)
			}
			var d *diagnostic.Error
			if !errors.As(fmt.Errorf("outer: %w", err), &d) {
				t.Fatal("cause lost")
			}
		})
	}
}

func TestSelectorErrorCommandBoundary(t *testing.T) {
	for _, logging := range []bool{false, true} {
		t.Run(fmt.Sprint(logging), func(t *testing.T) {
			m, mem, _, sq, rtc, _ := gtaFixture(t)
			r := m.hwsLeaves[resourceKey{hwsRTC, rtc}]
			def := m.rtcDefiner(r.owner, binary.BigEndian.Uint32(r.context[28:32]))
			def.context[34] = 10
			var lines []string
			if logging {
				m.ResourceTrace = func(f string, a ...any) { lines = append(lines, fmt.Sprintf(f, a...)) }
			}
			postGTA(t, m, mem, sq, gtaWQE(sq, rtc, 0, false, ethernetFrame()))
			if mem.data[0x4003f]>>4 != 0xd || len(r.entries) != 0 {
				t.Fatal("failed validation changed CQE or installed an entry")
			}
			if logging && (len(lines) != 1 || !strings.Contains(lines[0], "parser byte offset: 40")) {
				t.Fatalf("missing or repeated error: %v", lines)
			}
		})
	}
}

func TestSelectorErrorPacketBoundary(t *testing.T) {
	for _, logging := range []bool{false, true} {
		t.Run(fmt.Sprint(logging), func(t *testing.T) {
			m, mem, link, sq, rtc, table := gtaFixture(t)
			postGTA(t, m, mem, sq, gtaWQE(sq, rtc, 0, false, ethernetFrame()))
			gtaRoot(t, m, table)
			r := m.hwsLeaves[resourceKey{hwsRTC, rtc}]
			def := m.rtcDefiner(r.owner, binary.BigEndian.Uint32(r.context[28:32]))
			original := def.context[34]
			def.context[34] = 10
			var lines []string
			if logging {
				m.ResourceTrace = func(f string, a ...any) { lines = append(lines, fmt.Sprintf(f, a...)) }
			}
			packet := switchPacket{source: 0, frame: ethernetFrame()}
			_, _, _, err := m.walkFlowResult(table, switchMatch(packet), nil)
			var d *diagnostic.Error
			if !errors.As(err, &d) || !strings.Contains(err.Error(), "definer=") {
				t.Fatalf("walker lost error: %v", err)
			}
			if len(lines) != 0 {
				t.Fatal("lower layer logged error")
			}
			consumed, err := m.forwardSwitch(packet)
			if err != nil || !consumed || len(link.tx) != 0 {
				t.Fatalf("packet was not consumed as a drop: %v", err)
			}
			if logging && (len(lines) != 1 || !strings.HasPrefix(lines[0], "mlx5 packet-drop warning:") || !strings.Contains(lines[0], "parser byte offset: 40")) {
				t.Fatalf("missing or repeated error: %v", lines)
			}
			def.context[34] = original
			if _, err := m.forwardSwitch(packet); err != nil {
				t.Fatal(err)
			}
			if len(link.tx) != 1 {
				t.Fatal("rejected packet poisoned subsequent valid traffic")
			}
		})
	}
}

func TestSelectorErrorCleanupRetainsUnresolvedPacket(t *testing.T) {
	m, _, _, _, rtc, table := gtaFixture(t)
	gtaRoot(t, m, table)
	r := m.hwsLeaves[resourceKey{hwsRTC, rtc}]
	m.rtcDefiner(r.owner, binary.BigEndian.Uint32(r.context[28:32])).context[34] = 10
	if !m.enqueueSwitch(0, 0, ethernetFrame()) {
		t.Fatal("enqueue failed")
	}
	var lines []string
	m.ResourceTrace = func(f string, a ...any) { lines = append(lines, fmt.Sprintf(f, a...)) }
	m.discardSFPackets(0x8000)
	if m.switchDepth != 1 {
		t.Fatal("cleanup removed a packet without establishing its destination")
	}
	if len(lines) != 1 || !strings.Contains(lines[0], "queue-cleanup warning:") {
		t.Fatalf("diagnostic not handled: %v", lines)
	}
}

// Captured from Spark native OVS-DOCA after deploying selector diagnostics.
// RTC87, UID2, definer30 selects the first two tcp_icmp header bytes.
func TestCapturedVendorSelectorDiagnostic(t *testing.T) {
	data, err := os.ReadFile("testdata/selectors/vendor-definer-30.hex")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := hex.DecodeString(strings.TrimSpace(string(data)))
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) != 128 {
		t.Fatalf("descriptor length=%d", len(raw))
	}
	def := &hwsLeaf{owner: 2}
	copy(def.context[:], raw)
	// Keep the captured shape but select the still-unsupported next DW.
	def.context[32] = 95
	raw[32] = 95
	m, _ := sfManager(t)
	_, err = m.selectTag(def, [512]byte{})
	want := fmt.Sprintf("mlx5 selector validation failed\n  rejected condition: parser field or mask is unsupported\n  owner UID: 2\n  selector tag byte: 8\n  parser byte offset: 380\n  selector mask: 0xff\n  supported mask: 0x00\n  definer descriptor: %x", raw)
	if err == nil || err.Error() != want {
		t.Fatalf("got %v\nwant %s", err, want)
	}
}
