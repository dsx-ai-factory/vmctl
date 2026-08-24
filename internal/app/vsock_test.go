// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"bytes"
	"context"
	"errors"
	"net"
	"strings"
	"testing"
)

func TestVsockServiceClassifiesDialFailure(t *testing.T) {
	wantErr := errors.New("dial failed")
	service := NewVsockService(func(context.Context, uint32, uint32) (net.Conn, error) {
		return nil, wantErr
	})
	_, err := service.Connect(t.Context(), ConnectVsockRequest{
		CID: 7, Port: 22, CIDLabel: "007", PortLabel: "22", Input: strings.NewReader(""), Output: &bytes.Buffer{},
	})
	if !errors.Is(err, wantErr) || !strings.Contains(err.Error(), "CID: 007") {
		t.Fatalf("Connect() error = %v", err)
	}
}

func TestVsockServicePreservesAbsentCapability(t *testing.T) {
	if service := NewVsockService(nil); service.Connect != nil {
		t.Fatalf("VsockService = %#v", service)
	}
}
