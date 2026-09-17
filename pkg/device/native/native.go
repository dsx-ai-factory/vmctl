// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package native owns the Go side of the QEMU/library lifetime boundary.
package native

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"

	"github.com/nvidia-dev/vmctl/pkg/device"
	"github.com/nvidia-dev/vmctl/pkg/device/transport"
)

type Instance struct {
	device.Model
	link *transport.Link
}

func Open(path string, factory device.Factory) (_ *Instance, returnErr error) {
	defer func() {
		if returnErr != nil && diagnostic.Primary(returnErr) == nil {
			returnErr = &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "native device cannot initialize", Cause: returnErr}
		}
	}()
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("inspect device launch configuration: %w", err)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return nil, errors.New("device launch configuration must be an owner-only regular file")
	}
	data, err := os.ReadFile(path) // #nosec G304 -- QEMU supplies the daemon-created owner-only launch file; reading that selected file is this boundary's purpose.
	if err != nil {
		return nil, fmt.Errorf("read device launch configuration: %w", err)
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var config transport.Config
	if err := decoder.Decode(&config); err != nil {
		return nil, fmt.Errorf("decode device launch configuration: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return nil, errors.Join(errors.New("trailing device launch configuration"), err)
	}
	link, err := transport.Open(config)
	if err != nil {
		return nil, err
	}
	model, err := factory(config.Port, link)
	if err != nil {
		return nil, errors.Join(err, link.Close())
	}
	return &Instance{Model: model, link: link}, nil
}

func (i *Instance) Close() error { return i.link.Close() }
