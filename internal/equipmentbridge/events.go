// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package equipmentbridge

import (
	"encoding/json"
	"time"

	"github.com/NVIDIA/vmctl/internal/diagnostic"
	"github.com/NVIDIA/vmctl/internal/domain"
)

// Emit only the operation and runtime evidence. Never export machine
// configuration, an entire command response or guest credentials.
type powerSnapshot struct {
	Boot   string `json:"boot_id"`
	PID    int    `json:"pid"`
	Status uint64 `json:"status"`
}

type powerEvent struct {
	At      time.Time      `json:"at"`
	Event   string         `json:"event"`
	Machine string         `json:"uuid"`
	Name    string         `json:"vm"`
	Source  string         `json:"source"`
	ID      uint64         `json:"id"`
	Code    uint64         `json:"code,omitempty"`
	Before  *powerSnapshot `json:"before,omitempty"`
	After   *powerSnapshot `json:"after,omitempty"`
}

func snapshot(m domain.Machine, status uint64) *powerSnapshot {
	s := &powerSnapshot{Status: status}
	if m.Runtime != nil {
		s.PID = m.Runtime.PID
		s.Boot = m.Runtime.BootID
	}
	return s
}

func (b *bridge) record(r request, event string, name string, before, after *powerSnapshot) error {
	if b.events == nil {
		return nil
	}
	out := powerEvent{At: time.Now().UTC(), Event: event, Machine: b.machine, Name: name, Source: r.Source, ID: r.ID, Code: r.Value, Before: before, After: after}
	if err := json.NewEncoder(b.events).Encode(out); err != nil {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "EquipmentBridge could not record the power event", Cause: err}
	}
	return nil
}
