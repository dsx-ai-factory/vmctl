// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"time"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/installermedia"
)

func (p *proxy) installStatus(ctx context.Context) (status installermedia.Status, result error) {
	defer func() {
		if result != nil {
			result = &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "DPU installation status is unavailable", Cause: result}
		}
	}()
	status.Phase = "waiting"
	if p.media == nil {
		return status, nil
	}
	id, err := p.media.accepted()
	if err != nil || id == "" {
		return status, err
	}
	status.RequestID = id
	address, err := p.resolve(p.instance.dpuMAC, p.instance.statusInterface)
	if err != nil {
		log.Printf("bmc-proxy: waiting for DPU status address: %v", err)
		return status, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet,
		(&url.URL{Scheme: "http", Host: net.JoinHostPort(address, installermedia.StatusPort), Path: installermedia.StatusPath}).String(), nil)
	if err != nil {
		return status, fmt.Errorf("create DPU installation status request: %w", err)
	}
	response, err := p.client.Do(request)
	if err != nil {
		// Endpoint absence is expected before the installer starts and during reboot.
		log.Printf("bmc-proxy: waiting for DPU installation status: %v", err)
		return status, nil
	}
	defer func() { result = errors.Join(result, response.Body.Close()) }()
	if response.StatusCode != http.StatusOK {
		return status, fmt.Errorf("DPU installation status returned HTTP %d", response.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, 4097))
	if err != nil {
		return status, fmt.Errorf("read DPU installation status: %w", err)
	}
	if len(raw) > 4096 {
		return status, errors.New("DPU installation status exceeds 4096 bytes")
	}
	var observed installermedia.Status
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&observed); err != nil {
		return status, fmt.Errorf("decode DPU installation status: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); err == nil {
		return status, errors.New("DPU installation status contains multiple JSON values")
	} else if !errors.Is(err, io.EOF) {
		return status, fmt.Errorf("DPU installation status has trailing data: %w", err)
	}
	if err := observed.Validate(); err != nil {
		return status, err
	}
	if observed.RequestID != id {
		return status, nil // An old OS or installer must not complete this attempt.
	}
	return observed, nil
}
