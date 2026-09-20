// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package device

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"

	"github.com/nvidia-dev/vmctl/internal/deviceartifact"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/domain"
)

func ValidName(name string) bool { return deviceartifact.ValidName(name) }

func failure(summary string, cause error) error {
	return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: summary, Cause: cause}
}

func unavailable(summary string, cause error) error {
	return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: summary, Cause: cause}
}

func LoadDescriptor(directory string) (domain.DeviceDescriptor, error) {
	var d domain.DeviceDescriptor
	data, err := os.ReadFile(filepath.Join(directory, "device.json")) // #nosec G304 -- the stack explicitly selects this trusted device source directory.
	if err != nil {
		return d, failure("device manifest cannot be read", err)
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&d); err != nil {
		return d, failure("device manifest is invalid", err)
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return d, failure("device manifest has trailing data", err)
	}
	return d, deviceartifact.ValidateDescriptor(d)
}
