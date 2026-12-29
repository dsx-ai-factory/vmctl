// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package equipmentbridge

import (
	"bytes"
	"encoding/json"
	"io"
	"testing"
)

type failingEventWriter struct{ writes int }

func (w *failingEventWriter) Write(p []byte) (int, error) {
	w.writes++
	if w.writes == 1 {
		return len(p), nil
	}
	return 0, io.ErrClosedPipe
}

func TestVerifiedRestartSurvivesEventFailure(t *testing.T) {
	b, p := testBridge()
	if !b.handle(t.Context(), mutation(1, 11)).OK {
		t.Fatal("start failed")
	}
	w := &failingEventWriter{}
	b.events = w
	for range 2 {
		if r := b.handle(t.Context(), mutation(2, 7)); !r.OK {
			t.Fatalf("verified restart reported as failed: %+v", r.Error)
		}
	}
	status := b.handle(t.Context(), []byte(`{"v":1,"id":3,"source":"client","op":"get","path":"board.dpu0.card.grace_bank.STATUS"}`))
	if !status.OK || status.Value == nil || *status.Value != powerOn || w.writes != 3 {
		t.Fatalf("status after restart: %+v, writes: %d", status, w.writes)
	}
	if r := b.handle(t.Context(), mutation(4, 7)); r.OK || r.Error == nil || r.Error.Code != "unavailable" {
		t.Fatalf("unexpected reply when request logging failed: %+v", r)
	}
	if len(p.actions) != 2 || p.actions[1] != "bound ForceRestart" {
		t.Fatalf("unexpected power operations: %v", p.actions)
	}
}

func TestEquipmentBridgeEvents(t *testing.T) {
	b, _ := testBridge()
	var buf bytes.Buffer
	b.events = &buf
	for range 2 {
		if r := b.handle(t.Context(), mutation(1, 11)); !r.OK {
			t.Fatal(r.Error)
		}
	}
	if r := b.handle(t.Context(), []byte(`{"v":1,"id":2,"source":"client","op":"get","path":"board.dpu0.card.grace_bank.STATUS"}`)); !r.OK {
		t.Fatal(r.Error)
	}
	lines := bytes.Split(bytes.TrimSpace(buf.Bytes()), []byte("\n"))
	if len(lines) != 3 {
		t.Fatalf("got %d events including retries", len(lines))
	}
	var events [3]powerEvent
	for i, kind := range []string{"request", "transition", "readback"} {
		e := &events[i]
		if err := json.Unmarshal(lines[i], e); err != nil {
			t.Fatal(err)
		}
		if e.Event != kind || e.Machine != "bound" || e.Name != "demo" || e.Source != "client" || e.At.IsZero() {
			t.Fatalf("event %d: %+v", i, e)
		}
	}
	req, done, read := events[0], events[1], events[2]
	if req.ID != 1 || req.Code != 11 || req.Before.Status != powerOff || req.After != nil || done.ID != req.ID || done.Code != req.Code || *done.Before != *req.Before || done.After.Status != powerOn || read.ID != 2 || *read.After != *done.After {
		t.Fatalf("incorrect evidence: %+v", events)
	}
}
