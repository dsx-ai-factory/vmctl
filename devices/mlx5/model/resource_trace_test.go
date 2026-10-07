// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"encoding/binary"
	"fmt"
	"strings"
	"testing"
)

func TestResourceTraceCounterDependenciesAndExhaustion(t *testing.T) {
	m, _ := sfManager(t)
	uid := steeringUID(t, m)
	counter := mustCommand(t, m, 0x939, steeringRequest(uid, 16))
	in := hwsRequest(uid, hwsSTC, 0, 144)
	in[12], in[33] = 2, 0xa
	stc := mustCommand(t, m, 0xa00, in)
	mustCommand(t, m, 0xa01, stcModify(uid, stc, 0, 0x14, 0, counter))
	var lines []string
	m.ResourceTrace = func(format string, args ...any) { lines = append(lines, fmt.Sprintf(format, args...)) }
	release := steeringRequest(uid, 16)
	binary.BigEndian.PutUint32(release[8:], counter)
	ownerStatus(t, m, 0x93a, release, 16, 6)
	log := strings.Join(lines, "\n")
	for _, want := range []string{"resource-reject status=0x6 site=flow_counter.go:", "opcode=0x93a", fmt.Sprintf("counter base=%d count=1 uid=%d", counter, uid), fmt.Sprintf("stc id=%d offset=0 uid=%d action=0x14 target=%d", stc, uid, counter), "inventory end"} {
		if !strings.Contains(log, want) {
			t.Fatalf("missing %q in %s", want, log)
		}
	}
	lines = nil
	request := steeringRequest(uid, 16)
	request[14] = 15
	ownerStatus(t, m, 0x939, request, 16, 0xf)
	if log = strings.Join(lines, "\n"); !strings.Contains(log, "counters=1/32768") || !strings.Contains(log, "status=0xf") {
		t.Fatal(log)
	}
	// Tracing must not change the dependency or its cleanup semantics.
	mustCommand(t, m, 0xa03, hwsRequest(uid, hwsSTC, stc, 16))
	mustCommand(t, m, 0x93a, release)
	mustCommand(t, m, 0x939, request)
}

func TestResourceTraceLevelFiltersSuccessfulCommands(t *testing.T) {
	m, _ := sfManager(t)
	uid := steeringUID(t, m)
	var lines []string
	m.ResourceTrace = func(format string, args ...any) { lines = append(lines, fmt.Sprintf(format, args...)) }
	mustCommand(t, m, 0x939, steeringRequest(uid, 16))
	if len(lines) != 0 {
		t.Fatalf("error level logged successful command: %v", lines)
	}
	m.ResourceTraceAll = true
	mustCommand(t, m, 0x939, steeringRequest(uid, 16))
	if len(lines) != 1 || !strings.Contains(lines[0], "opcode=0x939") || !strings.Contains(lines[0], "status=0x0") {
		t.Fatalf("debug lifecycle: %v", lines)
	}
}
