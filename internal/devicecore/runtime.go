// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package devicecore owns native model lifetime and private transport setup.
package devicecore

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/nvidia-dev/vmctl/internal/devicefs"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"

	"github.com/nvidia-dev/vmctl/internal/devicecore/transport"
	"github.com/nvidia-dev/vmctl/pkg/device"
)

type Instance struct {
	device.Model
	peers      *transport.Peers
	filesystem *devicefs.Filesystem
}

// Configuration is private vmd launch data, never the public device API.
type Configuration struct {
	transport.Configuration
	Filesystem string               `json:"filesystem,omitempty"`
	Interface  *device.PCIInterface `json:"interface,omitempty"`
}

type services struct{ filesystem *devicefs.Filesystem }

func (s services) FS() (device.FileSystem, error) {
	if s.filesystem == nil {
		return devicefs.Unavailable{}.FS()
	}
	return s.filesystem.FS()
}

func Open(path string, factory func(string, device.Peers, device.VMD) (device.Model, error)) (*Instance, error) {
	return OpenDeclared(path, func(port string, peers device.Peers, vmd device.VMD, _ *device.PCIInterface) (device.Model, error) {
		return factory(port, peers, vmd)
	})
}

func OpenDeclared(path string, factory func(string, device.Peers, device.VMD, *device.PCIInterface) (device.Model, error)) (_ *Instance, returnErr error) {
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
	var config Configuration
	if err := decoder.Decode(&config); err != nil {
		return nil, fmt.Errorf("decode device launch configuration: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return nil, errors.Join(errors.New("trailing device launch configuration"), err)
	}
	peers, err := transport.OpenPeers(config.Configuration)
	if err != nil {
		return nil, err
	}
	var filesystem *devicefs.Filesystem
	vmd := services{}
	if config.Filesystem != "" {
		filesystem, err = devicefs.Open(config.Filesystem)
		if err != nil {
			return nil, errors.Join(err, peers.Close())
		}
		vmd.filesystem = filesystem
	}
	closeServices := func() error {
		if filesystem != nil {
			return errors.Join(filesystem.Close(), peers.Close())
		}
		return peers.Close()
	}
	model, err := factory(config.Port, peers, vmd, config.Interface)
	if err != nil {
		return nil, errors.Join(err, closeServices())
	}
	if model == nil {
		return nil, errors.Join(errors.New("device factory returned no model"), closeServices())
	}
	return &Instance{Model: model, peers: peers, filesystem: filesystem}, nil
}

func (i *Instance) Close() error {
	var result error
	if model, ok := i.Model.(interface{ Close() error }); ok {
		result = model.Close()
	}
	if i.filesystem != nil {
		result = errors.Join(result, i.filesystem.Close())
	}
	// VFs borrow the PF's services; only their model belongs to this instance.
	if i.peers != nil {
		result = errors.Join(result, i.peers.Close())
	}
	if result != nil {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "native device shutdown failed", Cause: result}
	}
	return nil
}
