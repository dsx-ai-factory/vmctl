// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package controllerwire owns the private, inherited-connection controller protocol.
package controllerwire

import (
	"bufio"
	"encoding/json"
	"io"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/pkg/device"
)

type Port struct {
	ID     device.AttachmentID
	Grants []string
}
type Message struct {
	Version    int                   `json:"version,omitempty"`
	Activation string                `json:"activation,omitempty"`
	Ports      map[string]Port       `json:"ports,omitempty"`
	Method     string                `json:"method,omitempty"`
	Port       string                `json:"port,omitempty"`
	RequestID  string                `json:"request_id,omitempty"`
	After      uint64                `json:"after,omitempty"`
	Event      device.LifecycleEvent `json:"event,omitempty"`
	Failure    *Fault                `json:"failure,omitempty"`
}
type Fault struct {
	Code    diagnostic.Code
	Message string
}

func Error(err error) *Fault {
	if err == nil {
		return nil
	}
	code := diagnostic.CodeUnavailable
	if d := diagnostic.Primary(err); d != nil {
		code = d.Code
	}
	return &Fault{Code: code, Message: err.Error()}
}

type Stream struct {
	scanner *bufio.Scanner
	encoder *json.Encoder
}

func New(r io.Reader, w io.Writer) *Stream {
	s := bufio.NewScanner(r)
	s.Buffer(make([]byte, 4096), 64<<10)
	return &Stream{scanner: s, encoder: json.NewEncoder(w)}
}
func (s *Stream) Send(m Message) error {
	if err := s.encoder.Encode(m); err != nil {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "controller response cannot be sent", Cause: err}
	}
	return nil
}
func (s *Stream) Receive() (Message, error) {
	var m Message
	if !s.scanner.Scan() {
		if err := s.scanner.Err(); err != nil {
			return m, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "controller connection failed", Cause: err}
		}
		return m, io.EOF
	}
	if err := json.Unmarshal(s.scanner.Bytes(), &m); err != nil {
		return m, &diagnostic.Error{Code: diagnostic.CodeCorrupt, Summary: "controller message is invalid", Cause: err}
	}
	return m, nil
}
