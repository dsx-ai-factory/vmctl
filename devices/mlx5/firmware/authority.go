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

	"github.com/nvidia-dev/vmctl/devices/mlx5/control"
	"github.com/nvidia-dev/vmctl/devices/mlx5/management"
	"github.com/nvidia-dev/vmctl/devices/mlx5/packet"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/pkg/device"
)

const (
	Signature    = 0x3347464335584c4d
	Identity     = 0
	State        = 8
	Generation   = 16 // reading this latches an immutable configuration
	Mode         = 24
	SavedPCI     = 32
	EffectivePCI = 40
	DeviceID     = 48
	Serial       = 56 // four little-endian words, zero-padded after SerialLength
	FactoryMAC   = 88 // six little-endian bytes, zero means legacy generated identity
)

type Authority struct {
	FactoryMAC     [6]byte
	BootParameters *control.BootParameters
	current        atomic.Pointer[control.Configuration]
	failed         atomic.Bool
	latched        *control.Configuration // frontend thread only
	cancel         context.CancelFunc
	done           chan struct{}
	stopped        chan struct{}
	result         error
	reported       bool
	notifier       device.Notifier
}

func (a *Authority) SetNotifier(n device.Notifier) { a.notifier = n }

// Start runs only from OnAttach. File I/O belongs to the worker, and the
// server owns management writes after shared boot initialization.
func (a *Authority) Start(filesystem device.FileSystem, router *packet.Router) error {
	if a.done != nil {
		return storageError("Device authority is already started", nil)
	}
	subscription, err := router.Subscribe()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.cancel, a.done = cancel, make(chan struct{})
	a.stopped = make(chan struct{})
	go func() {
		defer close(a.stopped)
		defer subscription.Close()
		err := a.run(ctx, filesystem, router, subscription.Changes())
		a.result = err
		if err != nil {
			a.failed.Store(true)
			a.current.Store(nil)
		}
		close(a.done)
		if err != nil {
			if a.notifier != nil {
				a.notifier.Notify()
			}
		}
	}()
	return nil
}

func (a *Authority) Close() error {
	if a.cancel == nil {
		return nil
	}
	a.cancel()
	<-a.stopped
	a.cancel = nil
	return a.Check()
}

// Check reports a terminal worker failure once on the frontend event path.
func (a *Authority) Check() error {
	if a.done == nil || a.reported {
		return nil
	}
	select {
	case <-a.done:
		a.reported = true
		return a.result
	default:
		return nil
	}
}

func storageError(summary string, cause error) error {
	return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: summary, Cause: cause}
}

func (a *Authority) run(ctx context.Context, filesystem device.FileSystem, router *packet.Router, changes <-chan struct{}) (returnErr error) {
	if a.BootParameters != nil {
		if _, err := control.LoadBootConfiguration(ctx, filesystem, *a.BootParameters); err != nil {
			return err
		}
	} else if _, err := fs.Stat(filesystem, control.StateFile); errors.Is(err, fs.ErrNotExist) {
		if err := control.InitializeMAC(ctx, filesystem, control.ZeroTrust, a.FactoryMAC); err != nil {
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
	if a.FactoryMAC != ([6]byte{}) {
		if err := store.ConfigureFactoryMAC(ctx, a.FactoryMAC); err != nil {
			return err
		}
	}
	err = a.serve(ctx, store, router, changes)
	if errors.Is(err, context.Canceled) && ctx.Err() != nil {
		return nil
	}
	return err
}

func (a *Authority) serve(ctx context.Context, store *control.Store, router *packet.Router, changes <-chan struct{}) error {
	if err := a.publish(ctx, store); err != nil {
		return err
	}
	channels := []device.Peers{router.Control(), router.Management(), router.Configuration()}
	pending := make([]*device.Message, len(channels))
	watchers := make(map[device.PeerID]configFrame)
	var peerBuffer []device.PeerInfo
	for {
		progress := false
		for i, peers := range channels {
			if pending[i] == nil {
				message, ok := peers.TryReceive()
				if !ok {
					continue
				}
				progress = true
				peerBuffer = device.AppendPeers(peers, peerBuffer[:0])
				role := caller(peerBuffer, message.From)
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
				if i == 2 {
					if frame, valid := decodeConfig(reply); valid {
						watchers[message.From] = frame
					}
				}
				if err := a.publish(ctx, store); err != nil {
					return err
				}
			}
			message := pending[i]
			switch peers.TrySend(message.From, message.Data) {
			case device.SendFull: // retain the completed reply; never repeat a write
			case device.SendQueued, device.SendDisconnected:
				pending[i] = nil
				progress = true
			default:
				return storageError("Device authority cannot send a response", nil)
			}
		}
		// Successful discovery subscribes that authenticated attachment to
		// later committed generations. Capacity notifications retry a full
		// queue without replaying the management write or adding a timer.
		peerBuffer = device.AppendPeers(channels[2], peerBuffer[:0])
		for _, peer := range peerBuffer {
			frame, exists := watchers[peer.ID]
			if !exists {
				continue
			}
			if !peer.Connected {
				frame.config.Generation = 0
				watchers[peer.ID] = frame
				continue
			}
			current := a.current.Load()
			if current == nil || frame.config.Generation == current.Generation {
				continue
			}
			frame.config = *current
			switch router.Configuration().TrySend(peer.ID, frame.encode()) {
			case device.SendQueued:
				watchers[peer.ID] = frame
				progress = true
			case device.SendFull, device.SendDisconnected:
			default:
				return storageError("Device authority cannot send a configuration update", nil)
			}
		}
		if progress {
			if err := ctx.Err(); err != nil {
				return err
			}
			continue
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case _, ok := <-changes:
			if !ok {
				return storageError("Device authority peer notifications closed", nil)
			}
		case <-router.Changes():
		}
	}
}

func caller(peers []device.PeerInfo, id device.PeerID) control.Role {
	for _, peer := range peers {
		if peer.ID == id {
			switch peer.Port {
			case "host":
				return control.Host
			case "dpu", "dpu-b":
				// dpu-b is the DPU's second physical port: the same embedded
				// management domain as "dpu", just a different physical PCI
				// function on the same board.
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
	previous := a.current.Swap(&c)
	if a.notifier != nil && (previous == nil || previous.Generation != c.Generation) {
		a.notifier.Notify()
	}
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
	if offset >= Serial && offset < Serial+32 && offset%8 == 0 {
		var word uint64
		for i := uint64(0); i < 8; i++ {
			index := offset - Serial + i
			if index < uint64(len(a.latched.Serial)) {
				word |= uint64(a.latched.Serial[index]) << (i * 8)
			}
		}
		return word
	}
	switch offset {
	case Mode:
		return uint64(a.latched.Mode)
	case SavedPCI:
		return a.latched.Saved.Word()
	case EffectivePCI:
		return a.latched.Effective.Word()
	case FactoryMAC:
		var word uint64
		for i, value := range a.latched.BaseMAC {
			word |= uint64(value) << (8 * i)
		}
		return word
	case DeviceID:
		return uint64(a.latched.DeviceID)
	}
	return 0
}
