// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package firmware owns the logical device's durable control authority.
// Storage and request execution run outside the frontend thread.
package firmware

import (
	"context"
	"errors"
	"io/fs"
	"sync/atomic"
	"time"

	"github.com/nvidia-dev/vmctl/devices/mlx5/control"
	"github.com/nvidia-dev/vmctl/devices/mlx5/management"
	"github.com/nvidia-dev/vmctl/devices/mlx5/packet"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/pkg/device"
)

const (
	Signature    = 0x3147464335584c4d
	Identity     = 0
	State        = 8
	Generation   = 16 // reading this latches an immutable configuration
	Mode         = 24
	SavedPCI     = 32
	EffectivePCI = 40
)

type Authority struct {
	current atomic.Pointer[control.Configuration]
	failed  atomic.Bool
	latched *control.Configuration // frontend thread only
	cancel  context.CancelFunc
	done    chan error
}

// Start runs only from OnAttach. File I/O belongs to the worker, and the
// server attachment is the logical device's sole state writer.
func (a *Authority) Start(filesystem device.FileSystem, router *packet.Router) error {
	if a.done != nil {
		return storageError("Device authority is already started", nil)
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.cancel, a.done = cancel, make(chan error, 1)
	go func() {
		err := a.run(ctx, filesystem, router)
		if err != nil {
			a.failed.Store(true)
			a.current.Store(nil)
		}
		a.done <- err
	}()
	return nil
}

func (a *Authority) Close() error {
	if a.cancel == nil {
		return nil
	}
	a.cancel()
	err := <-a.done
	a.cancel = nil
	return err
}

func storageError(summary string, cause error) error {
	return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: summary, Cause: cause}
}

func (a *Authority) run(ctx context.Context, filesystem device.FileSystem, router *packet.Router) (returnErr error) {
	if _, err := fs.Stat(filesystem, control.StateFile); errors.Is(err, fs.ErrNotExist) {
		if err := control.Initialize(ctx, filesystem, control.ZeroTrust); err != nil {
			return err
		}
	} else if err != nil {
		return storageError("Cannot inspect device firmware state", err)
	}
	store, err := control.Open(ctx, filesystem)
	if err != nil {
		return err
	}
	defer func() { returnErr = errors.Join(returnErr, store.Close()) }()
	err = a.serve(ctx, store, router)
	if errors.Is(err, context.Canceled) && ctx.Err() != nil {
		return nil
	}
	return err
}

func (a *Authority) serve(ctx context.Context, store *control.Store, router *packet.Router) error {
	if err := a.publish(ctx, store); err != nil {
		return err
	}
	channels := []device.Peers{router.Control(), router.Management(), router.Configuration()}
	pending := make([]*device.Message, len(channels))
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	for {
		for i, peers := range channels {
			if pending[i] == nil {
				message, ok := peers.TryReceive()
				if !ok {
					continue
				}
				role := caller(peers, message.From)
				if role == 0 {
					continue
				}
				reply, err := a.handle(ctx, store, i, role, message.Data)
				if err != nil {
					return err
				}
				if reply == nil {
					continue
				}
				pending[i] = &device.Message{From: message.From, Data: reply}
				if err := a.publish(ctx, store); err != nil {
					return err
				}
			}
			message := pending[i]
			switch peers.TrySend(message.From, message.Data) {
			case device.SendFull: // retain the completed reply; never repeat a write
			case device.SendQueued, device.SendDisconnected:
				pending[i] = nil
			default:
				return storageError("Device authority cannot send a response", nil)
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func caller(peers device.Peers, id device.PeerID) control.Role {
	for _, peer := range peers.List() {
		if peer.ID == id {
			switch peer.Port {
			case "host":
				return control.Host
			case "dpu":
				return control.DPU
			}
		}
	}
	return 0
}
func (a *Authority) publish(ctx context.Context, store *control.Store) error {
	c, err := store.Configuration(ctx)
	if err != nil {
		return err
	}
	a.current.Store(&c)
	return nil
}
func (a *Authority) handle(ctx context.Context, store *control.Store, channel int, role control.Role, data []byte) ([]byte, error) {
	switch channel {
	case 0:
		request, valid := control.DecodeRequest(data)
		if !valid {
			return nil, nil
		}
		response, err := store.Handle(ctx, role, request)
		if err != nil {
			return nil, err
		}
		encoded := response.Encode()
		return encoded[:], nil
	case 1:
		request, valid := management.Decode(data)
		if !valid || request.Reply() {
			return nil, nil
		}
		response, err := management.Handle(ctx, store, role, request)
		if err != nil {
			return nil, err
		}
		return response[:], nil
	case 2:
		request, valid := decodeConfig(data)
		if !valid || request.reply {
			return nil, nil
		}
		var c control.Configuration
		var err error
		if request.activate {
			if role != control.Host {
				return nil, nil
			}
			c, err = store.Activate(ctx, request.id)
		} else {
			c, err = store.Configuration(ctx)
		}
		if err != nil {
			return nil, err
		}
		request.reply, request.config = true, c
		return request.encode(), nil
	}
	return nil, nil
}

// Read latches one snapshot on Generation so a multi-register read cannot mix
// fields from different transactions. Guest writes cannot modify firmware.
func (a *Authority) Read(offset uint64, size uint32) uint64 {
	if size != 8 {
		return 0
	}
	switch offset {
	case Identity:
		return Signature
	case State:
		if a.failed.Load() {
			return 2
		}
		if a.current.Load() != nil {
			return 1
		}
		return 0
	case Generation:
		a.latched = a.current.Load()
		if a.latched != nil {
			return a.latched.Generation
		}
		return 0
	}
	if a.latched == nil {
		return 0
	}
	switch offset {
	case Mode:
		return uint64(a.latched.Mode)
	case SavedPCI:
		return a.latched.Saved.Word()
	case EffectivePCI:
		return a.latched.Effective.Word()
	}
	return 0
}
