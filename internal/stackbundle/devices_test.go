// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT
package stackbundle

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/NVIDIA/vmctl/internal/domain"
	"github.com/NVIDIA/vmctl/internal/state"
	"github.com/NVIDIA/vmctl/pkg/device"
)

type deviceRuntime struct {
	*testRuntime
	frozen int
}

func (r *deviceRuntime) FreezeDevices(_ context.Context, _ domain.Machine) error {
	if !r.paused {
		return errors.New("device freeze preceded CPU barrier")
	}
	r.frozen++
	return nil
}
func (r *deviceRuntime) CaptureDisk(ctx context.Context, m domain.Machine, parent, path string) error {
	if r.frozen != 3 {
		return errors.New("disk capture preceded device barrier")
	}
	return r.testRuntime.CaptureDisk(ctx, m, parent, path)
}

func TestDeviceCheckpointBarrierStorageAndLibraryRestore(t *testing.T) {
	s, path, runtime := fixture(t)
	s.Runtime = &deviceRuntime{testRuntime: runtime}
	source := t.TempDir()
	for _, name := range []string{"one", "two", "three"} {
		library := filepath.Join(source, name+".so")
		if err := os.WriteFile(library, []byte("pinned-library-"+name), 0600); err != nil {
			t.Fatal(err)
		}
		d := domain.VirtualDevice{ID: "dev-" + name, Name: "cluster/nic-" + name, Stack: "cluster", Library: library, Descriptor: device.Descriptor{ABI: 2, Name: "nic", Filesystem: true, Ports: map[string]device.PCIInterface{"nic": {Checkpoint: true, PCI: device.PCIIdentity{VendorID: 1, DeviceID: 2}, BARs: []uint64{4096}}}}, Ports: []domain.DevicePort{{Name: "nic", BindingID: "binding-" + name}}}
		if err := s.Store.AddDevice(t.Context(), d); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Store.Update(t.Context(), name, func(m *domain.Machine) error {
			m.Devices = []domain.DeviceAttachment{{Name: "nic", DeviceID: d.ID, Source: d.Name, Port: "nic", Library: library, Descriptor: d.Descriptor}}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		dir := filepath.Join(s.Store.Dir(), "devices", d.ID, "files")
		if err := os.MkdirAll(filepath.Join(dir, "empty"), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "identity"), []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Store.SetStackDeviceLifecycle(t.Context(), "cluster", true); err != nil {
		t.Fatal(err)
	}
	if err := s.Freeze(t.Context(), "cluster", path); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(source); err != nil {
		t.Fatal(err)
	}
	destination := state.MustNew(t.TempDir())
	s.Store = destination
	fixtureBase(t, s.Store)
	s.RestoreMachine = func(ctx context.Context, id, execution, accelerator string) error {
		devices, err := destination.ListDevices(ctx)
		if err != nil {
			return err
		}
		for _, d := range devices {
			if d.LifecycleEpoch == "" {
				return errors.New("restored device has no lifecycle authority")
			}
		}
		m, err := destination.Resolve(ctx, id)
		if err != nil {
			return err
		}
		bytes, err := os.ReadFile(m.Devices[0].Library)
		if err != nil {
			return err
		}
		if string(bytes) != "pinned-library-"+id {
			return errors.New("device library changed")
		}
		data, err := os.ReadFile(filepath.Join(destination.Dir(), "devices", "dev-"+id, "files", "identity"))
		if err != nil {
			return err
		}
		info, err := os.Stat(filepath.Join(destination.Dir(), "devices", "dev-"+id, "files", "empty"))
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return errors.New("empty device directory was not restored")
		}
		if string(data) != id {
			return errors.New("device storage changed")
		}
		return nil
	}
	s.UnfreezeMachine = func(context.Context, string) (domain.Machine, error) { return domain.Machine{}, nil }
	if err := s.Restore(t.Context(), path); err != nil {
		t.Fatal(err)
	}
}
