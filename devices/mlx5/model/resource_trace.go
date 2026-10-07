// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"encoding/binary"
	"fmt"
	"path/filepath"
	"runtime"
	"slices"
)

// resourceFailure preserves the firmware response and records the rejecting
// boundary. Opt-in diagnostics never change allocation or teardown policy.
func (m *Model) resourceFailure(out []byte, status byte) {
	out[0] = status
	if m.ResourceTrace == nil {
		return
	}
	pc, file, line, ok := runtime.Caller(1)
	site := "unknown"
	if ok {
		site = fmt.Sprintf("%s:%d", filepath.Base(file), line)
		if f := runtime.FuncForPC(pc); f != nil {
			site += " " + f.Name()
		}
	}
	m.ResourceTrace("mlx5 resource-reject status=%#x site=%s counters=%d/%d contexts=%d resources=%d objects=%d umem=%d mkeys=%d cqs=%d tables=%d hws_slots=%d", status, site, len(m.flowCounters), flowCounterLimit, len(m.userContexts), len(m.resources), len(m.objects), len(m.userMemory), len(m.mkeys)+len(m.registeredKeys), len(m.cqs), len(m.tables), len(m.hwsLeaves))
}

// traceResourceInventory logs allocation identities and dependency descriptors,
// not guest memory or packet payloads. Sorting makes snapshots comparable.
func (m *Model) traceResourceInventory() {
	if m.ResourceTrace == nil {
		return
	}
	var rows []string
	add := func(format string, args ...any) { rows = append(rows, fmt.Sprintf(format, args...)) }
	for key, life := range m.resourceLife {
		if life.retired {
			add("retired kind=%#x id=%d uid=%d count=%d incoming=%d", key.kind, key.id, life.owner, life.count, life.incoming)
		}
	}
	for uid := range m.userContexts {
		add("context uid=%d", uid)
	}
	for key, owner := range m.resourceOwners {
		add("resource kind=%#x id=%d uid=%d", key.kind, key.id, owner)
	}
	for id, c := range m.flowCounters {
		if id == c.base {
			add("counter base=%d count=%d uid=%d pd=%d", id, c.count, c.owner, c.pd)
		}
	}
	for key, leaf := range m.hwsLeaves {
		if leaf.count == 0 || key.id%leaf.count != 0 {
			continue
		}
		add("hws kind=%#x id=%d count=%d uid=%d context=%x actions=%d entries=%d indexed=%d slots=%d", key.kind, key.id, leaf.count, leaf.owner, leaf.context[:48], len(leaf.actions), len(leaf.entries), len(leaf.indexed), len(leaf.slots))
		for offset, ctx := range leaf.actions {
			add("stc id=%d offset=%d uid=%d action=%#x target=%d descriptor=%x", key.id, offset, leaf.owner, ctx[19], binary.BigEndian.Uint32(ctx[32:36]), ctx[16:48])
		}
	}
	for id, table := range m.tables {
		add("table id=%d uid=%d kind=%d vport=%d rtcs=%v groups=%d entries=%d", id, table.owner, table.kind, table.vport, table.rtcs, len(table.groups), len(table.entries))
		for index, e := range table.entries {
			add("entry table=%d index=%d group=%d counter=%d modify_header=%d destination=%d kind=%d action=%#x", id, index, e.group, e.counter, e.modifyHeader, e.destination, e.kind, e.action)
		}
	}
	for key, obj := range m.objects {
		add("queue kind=%#x id=%d uid=%d umem=%d doorbell_umem=%d queue_memory=%d doorbell_memory=%d reserved_pd=%d reserved_cq=%d reserved_xrcd=%d context=%x", key.kind, key.id, obj.owner, obj.umem, obj.doorbellUMEM, obj.queueMemory, obj.doorbellMemory, obj.reservedPD, obj.reservedCQ, obj.reservedXRCD, obj.context[:min(len(obj.context), 64)])
	}
	for id, cq := range m.cqs {
		add("cq id=%d uid=%d umem=%d doorbell_umem=%d", id, cq.owner, cq.umem, cq.doorbellUMEM)
	}
	for id, mem := range m.userMemory {
		add("umem id=%d uid=%d pages=%d", id, mem.owner, len(mem.pages))
	}
	for id, key := range m.registeredKeys {
		add("registered_key id=%d uid=%d memory=%d", id, key.owner, key.memory)
	}
	for id := range m.mkeys {
		add("mkey id=%d", id)
	}
	for id, header := range m.modifyHeaders {
		add("modify_header id=%d uid=%d", id, header.owner)
	}
	for id, meter := range m.meters {
		add("meter id=%d uid=%d", id, meter.owner)
	}
	slices.Sort(rows)
	m.ResourceTrace("mlx5 inventory begin rows=%d", len(rows))
	for _, row := range rows {
		m.ResourceTrace("mlx5 inventory %s", row)
	}
	m.ResourceTrace("mlx5 inventory end")
}

// The firmware/CQE boundary handles validation failures as protocol responses.
// Keep the complete wrapped diagnostic in the existing opt-in error log.
func (m *Model) traceValidationError(err error) {
	if m.ResourceTrace != nil {
		m.ResourceTrace("mlx5 validation-reject: %v", err)
	}
}

// Packet ingress/TX boundaries consume a malformed steering result by dropping
// that packet. This is recoverable: log the cause once, then continue servicing
// other packets rather than escalating it into a device/transport failure.
func (m *Model) tracePacketDrop(err error) {
	if m.ResourceTrace != nil {
		m.ResourceTrace("mlx5 packet-drop warning: %v", err)
	}
}
