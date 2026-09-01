// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package vmd

import (
	"encoding/json"
	"os"
	"strconv"
	"strings"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/vmdconfig"
)

const (
	configurationSnapshotVersion = 2
	ConfigurationEnvironment     = "VM_DAEMON_CONFIG"
)

type configurationSnapshot struct {
	Version int                 `json:"version"`
	Value   vmdconfig.VMDConfig `json:"value"`
}

func newConfigurationSnapshot(config vmdconfig.VMDConfig) (configurationSnapshot, error) {
	if config == (vmdconfig.VMDConfig{}) {
		config = vmdconfig.Default()
	}
	if err := config.Validate(); err != nil {
		return configurationSnapshot{}, err
	}
	return configurationSnapshot{Version: configurationSnapshotVersion, Value: config}, nil
}

func (s configurationSnapshot) validate() error {
	if s.Version != configurationSnapshotVersion {
		return &diagnostic.Error{
			Code: diagnostic.CodeConflict, Summary: "vm daemon configuration version does not match",
			Fields: []diagnostic.Field{
				{Label: "received version", Value: strconv.Itoa(s.Version)},
				{Label: "expected version", Value: strconv.Itoa(configurationSnapshotVersion)},
			},
			Hint: "restart vm-daemon.service so it uses the same vm executable",
		}
	}
	return s.Value.Validate()
}

func encodeConfigurationSnapshot(snapshot configurationSnapshot) (string, error) {
	if err := snapshot.validate(); err != nil {
		return "", err
	}
	payload, err := json.Marshal(snapshot)
	if err != nil {
		return "", &diagnostic.Error{Code: diagnostic.CodeInternal, Summary: "vm daemon configuration snapshot cannot be encoded", Cause: err}
	}
	return string(payload), nil
}

// ConfigFromEnvironment returns compiled defaults for an ordinary client or
// direct root invocation and decodes the daemon-provided immutable snapshot
// for a re-executed worker.
func ConfigFromEnvironment(lookup func(string) (string, bool)) (vmdconfig.VMDConfig, error) {
	if lookup == nil {
		lookup = os.LookupEnv
	}
	child, _ := lookup(ChildEnvironment)
	if child != "1" {
		config := vmdconfig.Default()
		return config, config.Validate()
	}
	raw, exists := lookup(ConfigurationEnvironment)
	if !exists || strings.TrimSpace(raw) == "" {
		return vmdconfig.VMDConfig{}, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "vm daemon configuration snapshot is missing"}
	}
	var snapshot configurationSnapshot
	if err := json.Unmarshal([]byte(raw), &snapshot); err != nil {
		return vmdconfig.VMDConfig{}, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "vm daemon configuration snapshot is invalid", Cause: err}
	}
	if err := snapshot.validate(); err != nil {
		return vmdconfig.VMDConfig{}, err
	}
	return snapshot.Value, nil
}
