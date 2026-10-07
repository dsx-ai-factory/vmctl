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

func TestRTCInvalidDefinerCountDiagnostic(t *testing.T) {
	data, err := os.ReadFile("testdata/rtc/vendor-by-offset-no-definer.hex")
	if err != nil {
		t.Fatal(err)
	}
	request, err := hex.DecodeString(strings.TrimSpace(string(data)))
	if err != nil {
		t.Fatal(err)
	}
	m, _ := sfManager(t)
	// Start with the captured vendor descriptor; mutate only the definer count
	// to a still-invalid value now that action tables are supported.
	request[37] = 2
	uid := binary.BigEndian.Uint16(request[2:4])
	err = m.validateRTC(uid, request[16:])
	want := fmt.Sprintf("mlx5 RTC validation failed\n  owner UID: 2\n  field: num_hash_definer (BY_OFFSET)\n  actual: 2\n  expected: 0 (action table) or 1 (hash-split)\n  RTC descriptor: %x", request[16:])
	if err == nil || err.Error() != want {
		t.Fatalf("got %v\nwant %s", err, want)
	}
	var detail *diagnostic.Error
	if !errors.As(fmt.Errorf("captured create RTC: %w", err), &detail) {
		t.Fatal("lost structured cause")
	}
	t.Log(err)
	// Replay through the command boundary with a real allocated UID.
	uid = steeringUID(t, m)
	binary.BigEndian.PutUint16(request[2:4], uid)
	var lines []string
	m.ResourceTrace = func(f string, a ...any) { lines = append(lines, fmt.Sprintf(f, a...)) }
	ownerStatus(t, m, 0xa00, request, 16, 3)
	logged := 0
	for _, line := range lines {
		if strings.HasPrefix(line, "mlx5 validation-reject:") {
			logged++
			if !strings.Contains(line, "create RTC uid=") || !strings.Contains(line, "field: num_hash_definer (BY_OFFSET)") {
				t.Fatal(line)
			}
		}
	}
	if logged != 1 {
		t.Fatalf("diagnostic logged %d times: %v", logged, lines)
	}
	m.ResourceTrace = nil
	ownerStatus(t, m, 0xa00, request, 16, 3)
}

func TestRTCValidationFieldErrors(t *testing.T) {
	cases := []struct {
		name  string
		at    int
		value byte
		field string
	}{
		{"match", 16, 1, "num_match_ste"}, {"reparse", 16, 0x20, "reparse mode"},
		{"mode", 16, 0x80, "update mode"}, {"hash definer", 21, 1, "num_hash_definer (hash update)"},
		{"reserved prefix", 0, 1, "reserved bytes [0:16]"}, {"reserved 20", 20, 1, "reserved byte 20"},
		{"depth", 22, 8, "log_depth"}, {"size", 23, 17, "log_size"},
		{"format", 24, 0, "STE format"}, {"direction", 25, 2, "table direction"},
		{"reserved middle", 26, 1, "reserved bytes [26:28]"}, {"reserved miss", 44, 1, "reserved byte 44"},
		{"reserved tail", 127, 1, "reserved bytes [48:128]"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m, _ := sfManager(t)
			uid := steeringUID(t, m)
			in := rtcRequest(t, m, uid, 0xa)
			ctx := in[16:]
			if err := m.validateRTC(uid, ctx); err != nil {
				t.Fatal(err)
			}
			ctx[tc.at] = tc.value
			err := m.validateRTC(uid, ctx)
			var d *diagnostic.Error
			if !errors.As(err, &d) || !strings.Contains(err.Error(), "field: "+tc.field+"\n") {
				t.Fatalf("wrong diagnostic: %v", err)
			}
		})
	}
}

func TestRTCReferenceDiagnostics(t *testing.T) {
	for _, ref := range []struct {
		at    int
		field string
	}{{16, "PD"}, {28, "definer"}, {32, "STC"}, {36, "STE"}, {44, "miss table"}} {
		t.Run(ref.field, func(t *testing.T) {
			m, _ := sfManager(t)
			uid := steeringUID(t, m)
			in := rtcRequest(t, m, uid, 0xa)
			binary.BigEndian.PutUint32(in[16+ref.at:], 0xffffff)
			err := m.validateRTC(uid, in[16:])
			if err == nil || !strings.Contains(err.Error(), "field: "+ref.field+" reference") || !strings.Contains(err.Error(), "actual: 16777215") {
				t.Fatal(err)
			}
		})
	}
	m, _ := sfManager(t)
	uid := steeringUID(t, m)
	in := rtcRequest(t, m, uid, 0xa)
	err := m.validateRTC(uid+1, in[16:])
	if err == nil || !strings.Contains(err.Error(), "owner") {
		t.Fatal(err)
	}
}

func TestGTAPreservesRTCValidationCause(t *testing.T) {
	m, _, _, sqID, rtcID, _ := gtaFixture(t)
	sq := m.objects[resourceKey{0x904, sqID}]
	if sq == nil {
		t.Fatal("missing SQ fixture")
	}
	rtc := m.hwsLeaves[resourceKey{hwsRTC, rtcID}]
	rtc.context[16] |= 0x40
	rtc.context[21] = 2
	commit, err := m.prepareGTA(sq, gtaWQE(sqID, rtcID, 0, false, ethernetFrame()))
	var d *diagnostic.Error
	if commit != nil || !errors.As(err, &d) || d.Summary != "mlx5 RTC validation failed" || !strings.Contains(err.Error(), "prepare GTA RTC id=") {
		t.Fatalf("lost cause: %v", err)
	}
}

func TestGTAValidationErrorCQEAndLogging(t *testing.T) {
	for _, logging := range []bool{false, true} {
		t.Run(fmt.Sprint(logging), func(t *testing.T) {
			m, mem, _, sq, rtc, _ := gtaFixture(t)
			leaf := m.hwsLeaves[resourceKey{hwsRTC, rtc}]
			leaf.context[16] |= 0x40
			leaf.context[21] = 2
			var lines []string
			if logging {
				m.ResourceTrace = func(f string, a ...any) { lines = append(lines, fmt.Sprintf(f, a...)) }
			}
			postGTA(t, m, mem, sq, gtaWQE(sq, rtc, 0, false, ethernetFrame()))
			if mem.data[0x40000+63]>>4 != 0xd {
				t.Fatal("RTC validation did not produce an error CQE")
			}
			if len(leaf.entries) != 0 || len(leaf.indexed) != 0 {
				t.Fatal("failed validation mutated RTC")
			}
			if logging {
				if len(lines) != 1 || !strings.Contains(lines[0], "prepare GTA RTC id=") || !strings.Contains(lines[0], "field: num_hash_definer (BY_OFFSET)") {
					t.Fatalf("lost or repeated diagnostic: %v", lines)
				}
			} else if len(lines) != 0 {
				t.Fatal(lines)
			}
		})
	}
}
