// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package device

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"reflect"
	"time"

	"github.com/nvidia-dev/vmctl/internal/action"
	"github.com/nvidia-dev/vmctl/internal/devicecore/transport"
	"github.com/nvidia-dev/vmctl/internal/devicepackage"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/internal/identifier"
	"github.com/nvidia-dev/vmctl/internal/state"
)

type Service struct {
	Store    *state.Store
	Build    func(context.Context, string, string) error
	Packages *devicepackage.Service
}

func (s Service) List(ctx context.Context) ([]domain.VirtualDevice, error) {
	return s.Store.ListDevices(ctx)
}

func (s Service) Resolve(ctx context.Context, name string) (domain.VirtualDevice, error) {
	devices, err := s.List(ctx)
	if err != nil {
		return domain.VirtualDevice{}, err
	}
	for _, d := range devices {
		if d.Name == name || d.ID == name {
			return d, nil
		}
	}
	return domain.VirtualDevice{}, &diagnostic.Error{Code: diagnostic.CodeNotFound, Summary: "virtual device not found", Fields: []diagnostic.Field{{Label: "device", Value: name}}, Hint: "run 'vm stack build' to prepare the device declaration", Cause: identifier.ErrNotFound}
}

// Ensure materializes the declaration before any machine binding. Artifacts are
// immutable for that declaration's lifetime; stack down removes its identity.
func (s Service) Ensure(ctx context.Context, stack, name, source string) (_ domain.VirtualDevice, returnErr error) {
	release, err := s.Store.ClaimStackOperation(ctx, stack)
	if err != nil {
		return domain.VirtualDevice{}, err
	}
	defer func() { returnErr = errors.Join(returnErr, release()) }()
	if err := s.Store.CheckStackActive(ctx, stack); err != nil {
		return domain.VirtualDevice{}, err
	}
	var empty domain.VirtualDevice
	if !ValidName(name) {
		return empty, failure("invalid local device name", nil)
	}
	descriptor, err := LoadDescriptor(source)
	if err != nil {
		return empty, err
	}
	existing, err := s.Resolve(ctx, stack+"/"+name)
	if err == nil {
		if existing.Phase != "ready" {
			return empty, &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "device deletion is in progress", Fields: []diagnostic.Field{{Label: "device ID", Value: existing.ID}}, Hint: "retry 'vm stack down' to finish device cleanup"}
		}
		if existing.Image != "" || existing.Build != source || !reflect.DeepEqual(existing.Descriptor, descriptor) {
			return empty, &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "device declaration changed", Hint: "run 'vm stack down' before rebuilding the device"}
		}
		return existing, s.checkFilesystem(existing)
	}
	if !errors.Is(err, identifier.ErrNotFound) {
		return empty, err
	}
	id, err := identifier.New()
	if err != nil {
		return empty, unavailable("device identity could not be created", err)
	}
	directory := filepath.Join(s.Store.Dir(), "devices", id)
	if err := os.MkdirAll(directory, 0700); err != nil {
		return empty, unavailable("device artifact directory cannot be created", err)
	}
	d := domain.VirtualDevice{ID: id, Name: stack + "/" + name, Stack: stack, Build: source, Library: filepath.Join(directory, "device.so"), Descriptor: descriptor}
	if descriptor.Controller {
		d.Library = filepath.Join(directory, "controller")
	}
	if s.Build == nil {
		return empty, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "native device compiler is unavailable"}
	}
	if err := s.Build(ctx, source, d.Library); err != nil {
		return empty, errors.Join(err, os.RemoveAll(directory))
	}
	if err := s.prepareFilesystem(d); err != nil {
		return empty, errors.Join(err, os.RemoveAll(directory))
	}
	if err := preparePorts(&d); err != nil {
		return empty, errors.Join(err, os.RemoveAll(directory))
	}
	if err := s.Store.AddDevice(ctx, d); err != nil {
		return empty, errors.Join(err, os.RemoveAll(directory))
	}
	return s.Resolve(ctx, d.ID)
}

func preparePorts(d *domain.VirtualDevice) error {
	if len(d.Descriptor.Ports) < 2 || len(d.Descriptor.Ports) > 3 {
		return failure("device requires two or three ports", nil)
	}
	configs := make([]transport.Config, len(d.Descriptor.Ports))
	for i, port := range d.Descriptor.PortNames() {
		if d.Descriptor.Controller {
			id, err := identifier.New()
			if err != nil {
				return unavailable("controller attachment identity could not be created", err)
			}
			d.Ports = append(d.Ports, domain.DevicePort{Name: port, BindingID: id, Policy: transport.Config{Version: 1, BindingID: id, Port: port}})
			continue
		}
		config, err := identity(port)
		if err != nil {
			return err
		}
		configs[i] = config
	}
	if d.Descriptor.Controller {
		return nil
	}
	for i := range configs {
		if len(configs) == 2 {
			other := configs[1-i]
			configs[i].PeerID, configs[i].PeerCertificate = other.BindingID, other.Certificate
			// Abstract Unix sockets disappear when QEMU exits, including after a crash.
			configs[i].Network, configs[i].Address, configs[i].Server = "unix", "@vmctl-device-"+d.ID, i == 0
		}
		// Three-port membership is derived from the persisted local identities.
		d.Ports = append(d.Ports, domain.DevicePort{Name: configs[i].Port, BindingID: configs[i].BindingID, Policy: configs[i]})
	}
	return nil
}

func identity(port string) (transport.Config, error) {
	c := transport.Config{Version: 1, Port: port}
	id, err := identifier.New()
	if err != nil {
		return c, unavailable("device binding identity could not be created", err)
	}
	c.BindingID = id
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return c, unavailable("device identity key could not be created", err)
	}
	now := time.Now()
	template := &x509.Certificate{SerialNumber: big.NewInt(now.UnixNano()), Subject: pkix.Name{CommonName: id}, NotBefore: now.Add(-time.Minute), NotAfter: now.AddDate(1, 0, 0), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth, x509.ExtKeyUsageServerAuth}}
	c.Certificate, err = x509.CreateCertificate(rand.Reader, template, template, pub, key)
	if err != nil {
		return c, unavailable("device identity certificate could not be created", err)
	}
	c.PrivateKey, err = x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return c, unavailable("device identity key could not be encoded", err)
	}
	return c, nil
}

func (s Service) RemoveStack(ctx context.Context, stack string) error {
	devices, err := s.List(ctx)
	if err != nil {
		return err
	}
	for _, d := range devices {
		if d.Stack == stack {
			if err := s.Remove(ctx, d.ID); err != nil {
				return err
			}
		}
	}
	return nil
}

// Remove retains the catalog owner through filesystem cleanup. Repeating an
// interrupted removal is safe, including after the files are already absent.
func (s Service) Remove(ctx context.Context, id string) (returnErr error) {
	release, err := s.Store.ClaimMachineOperation(ctx, "device-removal:"+id)
	if err != nil {
		return err
	}
	defer func() { returnErr = errors.Join(returnErr, release()) }()
	if err := s.Store.BeginDeviceRemoval(ctx, id); err != nil {
		if errors.Is(err, identifier.ErrNotFound) {
			return nil
		}
		return err
	}
	if id == "" || id == "." || id == ".." || filepath.Base(id) != id {
		return failure("device artifact identity is invalid", nil)
	}
	directory := filepath.Join(s.Store.Dir(), "devices", id)
	if err := action.Do(ctx, "remove virtual device artifacts", func() error {
		if err := os.RemoveAll(directory); err != nil {
			return err
		}
		// Persist directory-entry removal before forgetting its durable owner.
		parent, err := os.Open(filepath.Dir(directory))
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		return errors.Join(parent.Sync(), parent.Close())
	}); err != nil {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "device artifact cleanup failed", Fields: []diagnostic.Field{{Label: "device ID", Value: id}, {Label: "expected path", Value: directory}}, Hint: "restore access to the device directory and retry 'vm stack down'", Cause: err}
	}
	return s.Store.RemoveDeletingDevice(ctx, id)
}

// Reconcile resumes only deletions already authorized in durable state.
func (s Service) Reconcile(ctx context.Context) error {
	devices, err := s.List(ctx)
	if err != nil {
		return err
	}
	for _, d := range devices {
		if d.Phase == "deleting" {
			if err := s.Remove(ctx, d.ID); err != nil {
				return err
			}
		}
	}
	return nil
}
