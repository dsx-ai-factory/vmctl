// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"io"
	"net"
	"time"

	"github.com/awrenn/vm/internal/diagnostic"
)

type DialVsock func(context.Context, uint32, uint32) (net.Conn, error)
type ConnectVsock func(context.Context, ConnectVsockRequest) (ConnectVsockResponse, error)

type ConnectVsockRequest struct {
	CID       uint32
	Port      uint32
	CIDLabel  string
	PortLabel string
	Input     io.Reader
	Output    io.Writer
}

type ConnectVsockResponse struct{}

type VsockService struct {
	Connect ConnectVsock
}

func NewVsockService(dial DialVsock) VsockService {
	if dial == nil {
		return VsockService{}
	}
	return VsockService{Connect: func(ctx context.Context, request ConnectVsockRequest) (_ ConnectVsockResponse, returnErr error) {
		operationCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		connection, err := dial(operationCtx, request.CID, request.Port)
		if err != nil {
			return ConnectVsockResponse{}, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "vsock endpoint could not be connected", Fields: []diagnostic.Field{{Label: "CID", Value: request.CIDLabel}, {Label: "port", Value: request.PortLabel}}, Cause: err}
		}
		defer func() {
			if closeErr := connection.Close(); closeErr != nil && returnErr == nil {
				returnErr = &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "vsock connection could not be closed", Fields: []diagnostic.Field{{Label: "CID", Value: request.CIDLabel}, {Label: "port", Value: request.PortLabel}}, Cause: closeErr}
			}
		}()
		writeDone := make(chan error, 1)
		go func() {
			_, copyErr := io.Copy(connection, request.Input)
			writeDone <- copyErr
		}()
		if _, err := io.Copy(request.Output, connection); err != nil {
			return ConnectVsockResponse{}, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "vsock stream failed", Fields: []diagnostic.Field{{Label: "direction", Value: "guest to standard output"}}, Cause: err}
		}
		select {
		case err := <-writeDone:
			if err != nil {
				return ConnectVsockResponse{}, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "vsock stream failed", Fields: []diagnostic.Field{{Label: "direction", Value: "standard input to guest"}}, Cause: err}
			}
		default:
		}
		return ConnectVsockResponse{}, nil
	}}
}
