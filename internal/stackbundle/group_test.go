// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES.
// SPDX-License-Identifier: MIT
package stackbundle

import (
	"context"
	"errors"
	"github.com/NVIDIA/vmctl/internal/domain"
	"github.com/NVIDIA/vmctl/internal/guestenv"
	"github.com/NVIDIA/vmctl/internal/identity"
	"github.com/NVIDIA/vmctl/internal/state"
	"github.com/NVIDIA/vmctl/pkg/device"
	"os"
	"path/filepath"
	"testing"
)

func groupFixture(t *testing.T) (Service, string, *testRuntime) {
	t.Helper()
	s, path, r := fixture(t)
	source := filepath.Join(t.TempDir(), "fabric.yaml")
	if err := os.WriteFile(source, []byte("version: '0.6'\nname: fabric\nvms: {}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.Store.UpsertStackRegistration(t.Context(), domain.StackRegistration{Name: "fabric", Source: source}); err != nil {
		t.Fatal(err)
	}
	m, err := s.Store.Resolve(t.Context(), "one")
	if err != nil {
		t.Fatal(err)
	}
	m.ID, m.Name, m.Stack = "switch", "switch", "fabric"
	if err = s.Store.Add(t.Context(), m); err != nil {
		t.Fatal(err)
	}
	network := domain.Network{ID: "fabric-link", Name: "fabric-link", Stack: "fabric", MTU: 1500}
	if err = s.Store.AddNetwork(t.Context(), network); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"one", "switch"} {
		mac := "02:00:00:00:00:01"
		if id == "switch" {
			mac = "02:00:00:00:00:02"
		}
		if _, err = s.Store.Update(t.Context(), id, func(m *domain.Machine) error {
			m.NICs = []domain.MachineNIC{{NetworkID: network.ID, NetworkName: network.Name, AttachmentID: "nic-" + id, MAC: mac}}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	s.WithFrozen = func(ctx context.Context, ids []string, fn func([]domain.Machine) error) error {
		if len(ids) != 4 {
			return errors.New("missing group member")
		}
		var machines []domain.Machine
		for _, id := range ids {
			m, err := s.Store.Update(ctx, id, func(m *domain.Machine) error { m.State = domain.MachineFrozen; return nil })
			if err != nil {
				return err
			}
			machines = append(machines, m)
		}
		r.paused = true
		return fn(machines)
	}
	return s, path, r
}
func TestFreezeConnectedStacksAsOneGroup(t *testing.T) {
	s, path, _ := groupFixture(t)
	if err := s.Freeze(t.Context(), "cluster,fabric", path); err != nil {
		t.Fatal(err)
	}
	b, err := Read(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	if len(b.Machines) != 4 || len(b.Networks) != 1 || b.Machines["switch"].Spec.Stack != "fabric" {
		t.Fatal("group lost members or ownership")
	}
	for _, name := range []string{"one", "two", "three", "switch"} {
		if _, ok := b.Machines[name]; !ok {
			t.Fatal("missing member", name)
		}
	}
}

func TestGroupRestoreRetainsOwnersAndKeysAndRebindsDefault(t *testing.T) {
	s, path, r := groupFixture(t)
	for _, stack := range []string{"cluster", "fabric"} {
		key, err := identity.NewKey()
		if err != nil {
			t.Fatal(err)
		}
		if err = s.Store.PutKey(t.Context(), key); err != nil {
			t.Fatal(err)
		}
		reg, err := s.Store.StackRegistration(t.Context(), stack)
		if err != nil {
			t.Fatal(err)
		}
		reg.SSHKeyID = key.ID
		if err = s.Store.UpsertStackRegistration(t.Context(), reg); err != nil {
			t.Fatal(err)
		}
		public, err := key.PublicKey()
		if err != nil {
			t.Fatal(err)
		}
		all, err := s.Store.List(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range all {
			if m.Stack != stack {
				continue
			}
			if _, err = s.Store.Update(t.Context(), m.ID, func(m *domain.Machine) error {
				m.Env = map[string]string{guestenv.SSHAuthorizedKeyEnvironment: public}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := s.Store.AddNetwork(t.Context(), domain.Network{ID: "source-default", Name: "default", MTU: 1500}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Store.Update(t.Context(), "switch", func(m *domain.Machine) error {
		m.NICs = append(m.NICs, domain.MachineNIC{Slot: 1, NetworkID: "source-default", NetworkName: "default", AttachmentID: "default-nic", MAC: "02:00:00:00:00:03"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.Freeze(t.Context(), "cluster,fabric", path); err != nil {
		t.Fatal(err)
	}
	b, err := Read(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	if len(b.Group) != 1 || b.SSHKey.ID == b.Group[0].Key.ID || b.Version != groupVersion {
		t.Fatal("independent stack identities lost")
	}
	// Protected transport must carry the additional manifest and keys too.
	encrypted := filepath.Join(t.TempDir(), "encrypted")
	if err = Protect(t.Context(), path, encrypted, "group-test-password"); err != nil {
		t.Fatal(err)
	}
	plaintext := filepath.Join(t.TempDir(), "plain")
	if err = Unprotect(t.Context(), encrypted, plaintext, "group-test-password"); err != nil {
		t.Fatal(err)
	}
	path = plaintext
	destination := state.MustNew(t.TempDir())
	fixtureBase(t, destination)
	if err = destination.AddNetwork(t.Context(), domain.Network{ID: "target-default", Name: "default", MTU: 1500}); err != nil {
		t.Fatal(err)
	}
	s.Store = destination
	var events []string
	s.RestoreMachine = func(ctx context.Context, id, path, accelerator string) error {
		if !r.paused {
			return errors.New("lost paused group")
		}
		for _, name := range []string{"cluster", "fabric"} {
			if _, err := destination.StackRegistration(ctx, name); err != nil {
				return err
			}
		}
		m, err := destination.Resolve(ctx, id)
		if err != nil {
			return err
		}
		if id == "switch" && (m.Stack != "fabric" || m.NICs[1].NetworkID != "target-default" || m.NICs[1].AttachmentID != "default-nic") {
			return errors.New("network rebind changed guest identity")
		}
		if _, err := destination.GuestSSHIdentity(ctx, m); err != nil {
			return err
		}
		events = append(events, "load")
		return nil
	}
	s.UnfreezeMachine = func(ctx context.Context, id string) (domain.Machine, error) {
		if len(events) < 4 {
			return domain.Machine{}, errors.New("resumed before entire group loaded")
		}
		events = append(events, "resume")
		return domain.Machine{}, nil
	}
	if err = s.Restore(t.Context(), path); err != nil {
		t.Fatal(err)
	}
	if len(events) != 8 {
		t.Fatal("incomplete group restore", events)
	}
}

func TestGroupRejectsOutsideNetworkMemberBeforePause(t *testing.T) {
	s, path, r := groupFixture(t)
	m, err := s.Store.Resolve(t.Context(), "one")
	if err != nil {
		t.Fatal(err)
	}
	m.ID, m.Name, m.Stack = "outsider", "outsider", "other"
	m.NICs[0].MAC = "02:00:00:00:00:04"
	m.NICs[0].AttachmentID = "outside-nic"
	if err = s.Store.Add(t.Context(), m); err != nil {
		t.Fatal(err)
	}
	err = s.Freeze(t.Context(), "cluster,fabric", path)
	want := "checkpoint group has an outside network attachment\n  system error: machine outsider, network fabric-link"
	if err == nil || err.Error() != want || r.paused {
		t.Fatalf("error=%v paused=%v", err, r.paused)
	}
	if _, err = os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("published invalid group")
	}
}

func TestGroupDeviceLibrariesRetainIndependentOwners(t *testing.T) {
	s, path, r := groupFixture(t)
	// Three attached machines exercise the native freeze barrier used by the
	// existing device fixture, with the same local device name in both stacks.
	s.Runtime = &deviceRuntime{testRuntime: r}
	for _, name := range []string{"one", "two", "switch"} {
		m, err := s.Store.Resolve(t.Context(), name)
		if err != nil {
			t.Fatal(err)
		}
		local := "nic"
		if name == "two" {
			local = "other"
		}
		library := filepath.Join(t.TempDir(), "library.so")
		if err = os.WriteFile(library, []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
		d := domain.VirtualDevice{ID: "dev-" + name, Name: m.Stack + "/" + local, Stack: m.Stack, Library: library, Descriptor: device.Descriptor{ABI: 2, Name: "nic", Ports: map[string]device.PCIInterface{"nic": {Checkpoint: true, PCI: device.PCIIdentity{VendorID: 1, DeviceID: 2}, BARs: []uint64{4096}}}}, Ports: []domain.DevicePort{{Name: "nic", BindingID: "binding-" + name}}}
		if err = s.Store.AddDevice(t.Context(), d); err != nil {
			t.Fatal(err)
		}
		if _, err = s.Store.Update(t.Context(), name, func(m *domain.Machine) error {
			m.Devices = []domain.DeviceAttachment{{Name: "nic", DeviceID: d.ID, Source: d.Name, Port: "nic", Library: library, Descriptor: d.Descriptor}}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	for _, stack := range []string{"cluster", "fabric"} {
		if err := s.Store.SetStackDeviceLifecycle(t.Context(), stack, true); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Freeze(t.Context(), "cluster,fabric", path); err != nil {
		t.Fatal(err)
	}
	b, err := Read(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	if len(b.Devices) != 3 {
		t.Fatalf("devices=%d", len(b.Devices))
	}
	destination := state.MustNew(t.TempDir())
	fixtureBase(t, destination)
	s.Store = destination
	loaded := 0
	s.RestoreMachine = func(ctx context.Context, id, execution, accelerator string) error {
		m, err := destination.Resolve(ctx, id)
		if err != nil {
			return err
		}
		if len(m.Devices) == 0 {
			return nil
		}
		devices, err := destination.ListDevices(ctx)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(m.Devices[0].Library)
		if err != nil {
			return err
		}
		var d domain.VirtualDevice
		for _, candidate := range devices {
			if candidate.ID == m.Devices[0].DeviceID {
				d = candidate
			}
		}
		if d.Stack != m.Stack || d.LifecycleEpoch == "" || string(data) != id {
			return errors.New("group device lost ownership or pinned library")
		}
		loaded++
		return nil
	}
	s.UnfreezeMachine = func(context.Context, string) (domain.Machine, error) { return domain.Machine{}, nil }
	if err = s.Restore(t.Context(), path); err != nil {
		t.Fatal(err)
	}
	if loaded != 3 {
		t.Fatalf("loaded devices=%d", loaded)
	}
}
