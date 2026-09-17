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
	"regexp"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/domain"
)

var localName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}$`)

func ValidName(name string) bool { return localName.MatchString(name) }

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
	if d.ABI != 1 || !ValidName(d.Name) || len(d.Ports) != 2 || d.Ports[0] == d.Ports[1] || !ValidName(d.Ports[0]) || !ValidName(d.Ports[1]) || d.VendorID == 0 || d.DeviceID == 0 || d.BARSize < 4096 || d.BARSize > 1<<30 || d.BARSize&(d.BARSize-1) != 0 {
		return d, failure("device manifest requires ABI 1, two distinct ports, PCI IDs and a power-of-two BAR size", nil)
	}
	return d, nil
}
