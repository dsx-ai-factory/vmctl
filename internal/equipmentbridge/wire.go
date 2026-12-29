// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package equipmentbridge

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/NVIDIA/vmctl/internal/diagnostic"
)

// Power-only subset of the BF4 harness command schema v1.3 (wire version 1).
const cardID = 0x42463443 // "BF4C", checked by InfraSim when it starts a session.

type request struct {
	ID     uint64
	Source string
	Op     string
	Path   string
	Value  uint64
	Action string
}

func (r request) readsID() bool {
	return r.Op == "get" && strings.HasSuffix(r.Path, ".grace_bank.ID")
}

func (r request) powerAction() string {
	if r.Op != "mutate" {
		return ""
	}
	switch r.Value {
	case 3:
		return "PowerCycle"
	case 7:
		return "ForceRestart"
	case 8:
		return "GracefulShutdown"
	case 10:
		return "ForceOff"
	case 11:
		return "On"
	}
	return ""
}

// Decode flat tokens instead of a struct. encoding/json otherwise accepts
// duplicate keys and case-insensitive spellings of fields that select power.
func readFields(frame []byte) (map[string]json.Token, error) {
	fields := make(map[string]json.Token, 6)
	dec := json.NewDecoder(bytes.NewReader(frame))
	dec.UseNumber()
	first, err := dec.Token()
	if err != nil || first != json.Delim('{') {
		return fields, protocolError("invalid_value", "expected a JSON object", err)
	}
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return fields, protocolError("invalid_value", "invalid request key", err)
		}
		name, ok := key.(string)
		if !ok {
			return fields, protocolError("invalid_value", "expected a request key", nil)
		}
		if _, seen := fields[name]; seen {
			return fields, protocolError("invalid_value", "duplicate request key", nil)
		}
		value, err := dec.Token()
		if err != nil {
			return fields, protocolError("invalid_value", "invalid request value", err)
		}
		if _, nested := value.(json.Delim); nested {
			return fields, protocolError("invalid_value", "expected a scalar request value", nil)
		}
		fields[name] = value
	}
	if _, err := dec.Token(); err != nil {
		return fields, protocolError("invalid_value", "incomplete request", err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return fields, protocolError("invalid_value", "unexpected data after request", err)
	}
	return fields, nil
}

func unsigned(token json.Token) (uint64, error) {
	// ParseUint rejects empty, fractional and exponential forms, and keeps
	// the entire uint64 range without an intermediate float64 conversion.
	n, _ := token.(json.Number)
	return strconv.ParseUint(n.String(), 10, 64)
}

func decode(frame []byte, device string) (request, error) {
	var r request
	fields, err := readFields(frame)
	id, idErr := unsigned(fields["id"])
	if idErr == nil {
		r.ID = id
	}
	if err != nil {
		return r, err
	}
	if idErr != nil {
		return r, protocolError("invalid_value", "request id must be an unsigned integer", idErr)
	}
	if !utf8.Valid(frame) || bytes.IndexByte(bytes.TrimSuffix(frame, []byte("\n")), '\n') >= 0 {
		return r, protocolError("invalid_value", "expected one UTF-8 line", nil)
	}
	if fields["v"] != json.Number("1") {
		return r, protocolError("invalid_value", "expected protocol version 1", nil)
	}
	r.Source, _ = fields["source"].(string)
	if r.Source == "" {
		return r, protocolError("invalid_value", "expected a nonempty source", nil)
	}
	r.Op, _ = fields["op"].(string)
	if _, scheduled := fields["at_ps"]; scheduled {
		return r, protocolError("unsupported", "scheduled requests are not supported", nil)
	}
	// Each operation has a fixed set of required keys. Enforce its exact size
	// as well as checking every required key, so extra keys cannot be ignored.
	card := "board." + device + ".card."
	switch r.Op {
	case "get", "mutate":
		r.Path, _ = fields["path"].(string)
		if r.Path == "" {
			return r, protocolError("invalid_value", "expected a register path", nil)
		}
		if r.Op == "get" {
			if len(fields) != 5 {
				return r, protocolError("invalid_value", "unexpected get fields", nil)
			}
			if r.Path != card+"grace_bank.ID" && r.Path != card+"grace_bank.STATUS" {
				return r, protocolError("unknown_path", "unknown power register", nil)
			}
			return r, nil
		}
		if len(fields) != 6 {
			return r, protocolError("invalid_value", "expected only path and value for mutate", nil)
		}
		if r.Path != card+"ctrl_bank.COMMAND" {
			return r, protocolError("unknown_path", "unknown power command register", nil)
		}
		r.Value, err = unsigned(fields["value"])
		if err != nil || r.Value < 1 || r.Value > 11 {
			return r, protocolError("invalid_value", "expected a card command from 1 to 11", err)
		}
		if r.powerAction() == "" {
			return r, protocolError("unsupported", "card command has no VM power action", nil)
		}
	case "session":
		r.Action, _ = fields["action"].(string)
		if r.Action == "" || len(fields) != 5 {
			return r, protocolError("invalid_value", "expected only a session action", nil)
		}
		if r.Action != "stop" {
			return r, protocolError("unsupported", "only session stop is supported", nil)
		}
	default:
		return r, protocolError("invalid_value", "expected get, mutate or session", nil)
	}
	return r, nil
}

type response struct {
	V     uint8      `json:"v"`
	ID    uint64     `json:"id"`
	OK    bool       `json:"ok"`
	Value *uint64    `json:"value,omitempty"`
	Error *wireError `json:"error,omitempty"`
	stop  bool
}

type wireError struct {
	Code    string `json:"code"`
	Summary string `json:"summary"`
	detail  error
}

func (e *wireError) Error() string { return e.Summary }
func (e *wireError) Unwrap() error { return e.detail }

// Only the stable summary goes on the wire. Keep the cause for local diagnostics.
func protocolError(code, summary string, cause error) error {
	kind := diagnostic.CodeInvalidInput
	switch code {
	case "busy", "session_stopped":
		kind = diagnostic.CodeConflict
	case "unavailable":
		kind = diagnostic.CodeUnavailable
	case "internal":
		kind = diagnostic.CodeInternal
	}
	return &wireError{Code: code, Summary: summary, detail: &diagnostic.Error{
		Code: kind, Summary: summary, Cause: cause, CauseSensitive: true,
	}}
}

func success(id uint64) response { return response{V: 1, ID: id, OK: true} }

func reading(id, value uint64) response {
	r := success(id)
	r.Value = &value // Zero is a valid powered-on status.
	return r
}

func failure(id uint64, err error) response {
	var e *wireError
	if !errors.As(err, &e) {
		e = &wireError{Code: "unavailable", Summary: "VM power control unavailable"}
	}
	// Detach the local diagnostic from replies retained for replay.
	return response{V: 1, ID: id, Error: &wireError{Code: e.Code, Summary: e.Summary}}
}
