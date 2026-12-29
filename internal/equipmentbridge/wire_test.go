// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package equipmentbridge

import (
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/NVIDIA/vmctl/internal/diagnostic"
)

func TestWireRequests(t *testing.T) {
	const source = "infrasim.123.0123456789abcdef.0"
	for _, test := range []struct {
		line    string
		want    request
		readsID bool
	}{
		{`{"v":1,"id":0,"source":"infrasim.123.0123456789abcdef.0","op":"get","path":"board.dpu0.card.grace_bank.ID"}`,
			request{ID: 0, Source: source, Op: "get", Path: "board.dpu0.card.grace_bank.ID"}, true},
		{`{"v":1,"id":1,"source":"infrasim.123.0123456789abcdef.0","op":"get","path":"board.dpu0.card.grace_bank.STATUS"}`,
			request{ID: 1, Source: source, Op: "get", Path: "board.dpu0.card.grace_bank.STATUS"}, false},
		{`{"v":1,"id":2,"source":"infrasim.123.0123456789abcdef.0","op":"session","action":"stop"}`,
			request{ID: 2, Source: source, Op: "session", Action: "stop"}, false},
	} {
		got, err := decode([]byte(test.line+"\n"), "dpu0")
		if err != nil || got != test.want || got.powerAction() != "" || got.readsID() != test.readsID {
			t.Fatalf("decode(%s) = %+v, %v", test.line, got, err)
		}
	}
}

func TestWirePowerCommands(t *testing.T) {
	for code, action := range map[int]string{3: "PowerCycle", 7: "ForceRestart", 8: "GracefulShutdown", 10: "ForceOff", 11: "On"} {
		line := fmt.Sprintf(`{"id":18446744073709551615,"v":1,"source":"s","op":"mutate","path":"board.guest4.card.ctrl_bank.COMMAND","value":%d}`, code)
		r, err := decode([]byte(line), "guest4")
		if err != nil || r.Value != uint64(code) || r.ID != ^uint64(0) || r.powerAction() != action || r.readsID() {
			t.Fatalf("code %d: request=%+v action=%q error=%v", code, r, r.powerAction(), err)
		}
	}
}

func TestWireRejectsInvalidRequests(t *testing.T) {
	const prefix = `{"id":42,"v":1,"source":"s",`
	const status = `"op":"get","path":"board.dpu0.card.grace_bank.STATUS"`
	const mutate = `"op":"mutate","path":"board.dpu0.card.ctrl_bank.COMMAND","value":`
	for _, tail := range []string{
		status + `,"target":"another-vm"`, status + `,"value":null`, status + `,"V":1`, status + `,"id":999`,
		status + `,"op":"mutate"`, status + `,"path":"board.dpu0.card.ctrl_bank.COMMAND"`,
		`"op":"session","action":"stop","path":""`, `"op":"get","path":null`, `"op":"get","Path":"board.dpu0.card.grace_bank.ID"`,
		`"op":"session","action":null`, `"op":"get","path":[]`, `"op":"get","path":{}`,
		mutate + `true`, mutate + `"7"`, mutate + `null`, mutate + `7.0`, mutate + `7e0`, mutate + `-1`, mutate + `0`, mutate + `12`,
		mutate + `7,"value":10`, mutate + `7,"val\u0075e":10`, mutate + `7,"action":"stop"`, mutate + `7} {"bad":0`,
	} {
		r, err := decode([]byte(prefix+tail+"}"), "dpu0")
		if err == nil || r.ID != 42 || failure(r.ID, err).Error.Code != "invalid_value" || !diagnostic.IsCode(err, diagnostic.CodeInvalidInput) {
			t.Errorf("tail %s: request=%+v error=%v", tail, r, err)
		}
	}
	for _, line := range []string{`{}`, `[]`, `null`, `{"id":7,`, prefix + status, `{"id":1,"v":2,"source":"s",` + status + `}`,
		`{"v":1,"source":"s",` + status + `}`, `{"id":0,"v":1,"source":null,` + status + `}`, prefix + "\n" + status + `}`,
		`{"id":null,"v":1,"source":"s",` + status + `}`, `{"id":18446744073709551616,"v":1,"source":"s",` + status + `}`} {
		if _, err := decode([]byte(line), "dpu0"); err == nil {
			t.Errorf("accepted %s", line)
		}
	}
	for tail, code := range map[string]string{
		`"op":"get","path":"board.dpu1.card.grace_bank.ID"`:                  "unknown_path",
		`"op":"mutate","path":"board.dpu1.card.ctrl_bank.COMMAND","value":7`: "unknown_path",
		`"op":"mutate","path":"board.dpu0.card.grace_bank.STATUS","value":7`: "unknown_path",
		mutate + `7,"at_ps":32`: "unsupported", mutate + `4`: "unsupported",
		`"op":"session","action":"hold"`: "unsupported",
	} {
		r, err := decode([]byte(prefix+tail+"}"), "dpu0")
		if err == nil || failure(r.ID, err).Error.Code != code {
			t.Errorf("tail %s: error=%v, want %s", tail, err, code)
		}
	}
}

func TestWireResponses(t *testing.T) {
	secret := errors.New("private host details")
	err := protocolError("busy", "power operation in progress", secret)
	if !errors.Is(err, secret) || !diagnostic.IsCode(err, diagnostic.CodeConflict) || err.Error() != "power operation in progress" {
		t.Fatalf("diagnostic = %v", err)
	}
	for _, test := range []struct {
		reply response
		want  string
	}{
		{success(0), `{"v":1,"id":0,"ok":true}`},
		{reading(1, cardID), `{"v":1,"id":1,"ok":true,"value":1111897155}`},
		{reading(2, 0), `{"v":1,"id":2,"ok":true,"value":0}`},
		{failure(3, fmt.Errorf("wrapper: %w", err)), `{"v":1,"id":3,"ok":false,"error":{"code":"busy","summary":"power operation in progress"}}`},
		{failure(4, secret), `{"v":1,"id":4,"ok":false,"error":{"code":"unavailable","summary":"VM power control unavailable"}}`},
	} {
		got, err := json.Marshal(test.reply)
		if err != nil || string(got) != test.want {
			t.Errorf("json.Marshal = %s, %v, want %s", got, err, test.want)
		}
	}
}
