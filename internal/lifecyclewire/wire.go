// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package lifecyclewire owns the private native-device lifecycle protocol.
package lifecyclewire

import (
	"bufio"
	"encoding/json"
	"io"
	"path/filepath"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/pkg/device"
)

type Configuration struct {
	Socket     string `json:"socket"`
	Port       string `json:"port"`
	Generation string `json:"generation"`
}

func (c Configuration) Validate(port string) error {
	if !filepath.IsAbs(c.Socket) || c.Port != port || c.Port == "" || c.Generation == "" {
		return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "native device lifecycle launch configuration is invalid"}
	}
	return nil
}

func Socket(directory, id string) string {
	return filepath.Join(directory, "devices", id, "lifecycle.sock")
}

type Port struct {
	ID     device.AttachmentID
	Grants []string
}
type Message struct {
	Generation string                `json:"generation,omitempty"`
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
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "device lifecycle response cannot be sent", Cause: err}
	}
	return nil
}
func (s *Stream) Receive() (Message, error) {
	var m Message
	if !s.scanner.Scan() {
		if err := s.scanner.Err(); err != nil {
			return m, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "device lifecycle connection failed", Cause: err}
		}
		return m, io.EOF
	}
	if err := json.Unmarshal(s.scanner.Bytes(), &m); err != nil {
		return m, &diagnostic.Error{Code: diagnostic.CodeCorrupt, Summary: "device lifecycle message is invalid", Cause: err}
	}
	return m, nil
}
