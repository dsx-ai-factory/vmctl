// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package devicecore owns native model lifetime and private transport setup.
package devicecore

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"

	"github.com/nvidia-dev/vmctl/internal/devicecore/lifecycleclient"
	"github.com/nvidia-dev/vmctl/internal/devicecore/transport"
	"github.com/nvidia-dev/vmctl/internal/devicefs"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/lifecyclewire"
	"github.com/nvidia-dev/vmctl/pkg/device"
)

type Instance struct {
	device.Model
	services   *services
	peers      *transport.Peers
	filesystem *devicefs.Filesystem
}

// Configuration is private vmd launch data, never the public device API.
type Configuration struct {
	transport.Configuration
	Lifecycle  *lifecyclewire.Configuration `json:"lifecycle,omitempty"`
	Filesystem string                       `json:"filesystem,omitempty"`
	Interface  *device.PCIInterface         `json:"interface,omitempty"`
}

type services struct {
	filesystem *devicefs.Filesystem
	lifecycle  *lifecyclewire.Configuration
	ctx        context.Context
	cancel     context.CancelFunc
	mu         sync.Mutex
	clients    []device.LifecycleServices
}

func (s *services) Lifecycle(ctx context.Context) (device.LifecycleServices, error) {
	if s.lifecycle == nil {
		return devicefs.Unavailable{}.Lifecycle(ctx)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(s.ctx, cancel)
	defer stop()
	c, err := lifecycleclient.Open(ctx, *s.lifecycle)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ctx.Err() != nil {
		return nil, errors.Join(s.ctx.Err(), c.Close())
	}
	s.clients = append(s.clients, c)
	return c, nil
}
func (s *services) close() error {
	s.cancel()
	s.mu.Lock()
	defer s.mu.Unlock()
	var result error
	for _, c := range s.clients {
		result = errors.Join(result, c.Close())
	}
	return result
}

func (s *services) FS() (device.FileSystem, error) {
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
	if config.Lifecycle != nil {
		if err := config.Lifecycle.Validate(config.Port); err != nil {
			return nil, err
		}
	}
	peers, err := transport.OpenPeers(config.Configuration)
	if err != nil {
		return nil, err
	}
	var filesystem *devicefs.Filesystem
	serviceCtx, cancel := context.WithCancel(context.Background())
	vmd := &services{lifecycle: config.Lifecycle, ctx: serviceCtx, cancel: cancel}
	if config.Filesystem != "" {
		filesystem, err = devicefs.Open(config.Filesystem)
		if err != nil {
			return nil, errors.Join(err, vmd.close(), peers.Close())
		}
		vmd.filesystem = filesystem
	}
	closeServices := func() error {
		if filesystem != nil {
			return errors.Join(vmd.close(), filesystem.Close(), peers.Close())
		}
		return errors.Join(vmd.close(), peers.Close())
	}
	model, err := factory(config.Port, peers, vmd, config.Interface)
	if err != nil {
		return nil, errors.Join(err, closeServices())
	}
	if model == nil {
		return nil, errors.Join(errors.New("device factory returned no model"), closeServices())
	}
	return &Instance{Model: model, services: vmd, peers: peers, filesystem: filesystem}, nil
}

func (i *Instance) Close() error {
	var result error
	if model, ok := i.Model.(interface{ Close() error }); ok {
		result = errors.Join(result, model.Close())
	}
	if i.services != nil {
		result = errors.Join(result, i.services.close())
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
