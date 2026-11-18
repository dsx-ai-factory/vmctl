// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES.
// SPDX-License-Identifier: MIT
package stackbundle

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"fmt"
	"github.com/NVIDIA/vmctl/internal/devicecore/transport"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/NVIDIA/vmctl/internal/domain"
	"github.com/NVIDIA/vmctl/internal/state"
	"github.com/NVIDIA/vmctl/pkg/device"
)

func imageCheckpointFixture(t *testing.T) (Service, string, device.Descriptor) {
	t.Helper()
	s, path, runtime := fixture(t)
	s.Runtime = &deviceRuntime{testRuntime: runtime}
	registration, err := s.Store.StackRegistration(t.Context(), "cluster")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(registration.Source, []byte("version: '0.6'\nname: cluster\ndevices:\n  nic:\n    image: localhost/nic:old\n    parameters: {board: original}\nvms: {}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	library := filepath.Join(t.TempDir(), "device.so")
	if err := os.WriteFile(library, []byte("original decoder"), 0600); err != nil {
		t.Fatal(err)
	}
	descriptor := device.Descriptor{ABI: 2, Name: "nic", Filesystem: true, Ports: map[string]device.PCIInterface{}}
	d := domain.VirtualDevice{ID: "shared-nic", Name: "cluster/nic", Stack: "cluster", Image: "localhost/nic:old", ImageDigest: "sha256:" + strings.Repeat("a", 64), Library: library, Parameters: map[string]string{"board": "original"}}
	for _, name := range []string{"one", "two", "three"} {
		descriptor.Ports[name] = device.PCIInterface{Checkpoint: true, PCI: device.PCIIdentity{VendorID: 1, DeviceID: 2}, BARs: []uint64{4096}}
		public, private, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		template := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "binding-" + name}, NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth, x509.ExtKeyUsageServerAuth}}
		certificate, err := x509.CreateCertificate(rand.Reader, template, template, public, private)
		if err != nil {
			t.Fatal(err)
		}
		key, err := x509.MarshalPKCS8PrivateKey(private)
		if err != nil {
			t.Fatal(err)
		}
		policy := transport.Config{Version: 1, Port: name, BindingID: "binding-" + name, Certificate: certificate, PrivateKey: key}
		d.Ports = append(d.Ports, domain.DevicePort{Name: name, BindingID: policy.BindingID, MachineID: name, Policy: policy})
	}
	d.Descriptor = descriptor
	if err := s.Store.AddDevice(t.Context(), d); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"one", "two", "three"} {
		if _, err := s.Store.Update(t.Context(), name, func(m *domain.Machine) error {
			m.Devices = []domain.DeviceAttachment{{Name: "nic", DeviceID: d.ID, Source: d.Name, Port: name, Library: library, Descriptor: descriptor}}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	files := filepath.Join(s.Store.Dir(), "devices", d.ID, "files")
	if err := os.MkdirAll(files, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(files, "persistent"), []byte("captured device state"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.Store.SetStackDeviceLifecycle(t.Context(), "cluster", true); err != nil {
		t.Fatal(err)
	}
	if err := s.Freeze(t.Context(), "cluster", path); err != nil {
		t.Fatal(err)
	}
	return s, path, descriptor
}

func TestRestoreCompatibleDeviceImagePreservesSavedState(t *testing.T) {
	for _, protected := range []bool{false, true} {
		t.Run(fmt.Sprint(protected), func(t *testing.T) {
			s, plain, descriptor := imageCheckpointFixture(t)
			input, password := plain, ""
			if protected {
				input = filepath.Join(t.TempDir(), "encrypted")
				password = "test-password"
				if err := Protect(t.Context(), plain, input, password); err != nil {
					t.Fatal(err)
				}
			}
			original, err := os.ReadFile(filepath.Join(input, "bundle.json"))
			if err != nil {
				t.Fatal(err)
			}
			newLibrary := filepath.Join(t.TempDir(), "replacement.so")
			if err := os.WriteFile(newLibrary, []byte("corrected decoder"), 0600); err != nil {
				t.Fatal(err)
			}
			digest := "sha256:" + strings.Repeat("b", 64)
			pinned := "localhost/nic@" + digest
			calls := 0
			s.ResolveDeviceImage = func(context.Context, string) (DeviceImageReplacement, error) {
				calls++
				return DeviceImageReplacement{Reference: pinned, Digest: digest, Library: newLibrary, Descriptor: descriptor}, nil
			}
			s.Store = state.MustNew(t.TempDir())
			fixtureBase(t, s.Store)
			restored := 0
			s.RestoreMachine = func(ctx context.Context, id, execution, accelerator string) error {
				m, err := s.Store.Resolve(ctx, id)
				if err != nil {
					return err
				}
				if len(m.Devices) != 1 || m.Devices[0].DeviceID != "shared-nic" || m.Devices[0].Port != id {
					return errors.New("device attachment identity changed")
				}
				library, err := os.ReadFile(m.Devices[0].Library)
				if err != nil {
					return err
				}
				if string(library) != "corrected decoder" {
					return errors.New("replacement was not loaded")
				}
				ram, err := os.ReadFile(execution)
				if err != nil {
					return err
				}
				if string(ram) != "ram:"+id {
					return errors.New("saved guest RAM changed")
				}
				restored++
				return nil
			}
			s.UnfreezeMachine = func(context.Context, string) (domain.Machine, error) {
				if restored != 3 {
					return domain.Machine{}, errors.New("resumed before every machine was restored")
				}
				return domain.Machine{}, nil
			}
			if err := s.RestoreWithDeviceImages(t.Context(), input, password, map[string]string{"cluster/nic": "localhost/nic:fixed"}); err != nil {
				t.Fatal(err)
			}
			if restored != 3 || calls != 1 {
				t.Fatalf("restored=%d resolver calls=%d", restored, calls)
			}
			devices, err := s.Store.ListDevices(t.Context())
			if err != nil || len(devices) != 1 {
				t.Fatal("missing restored device", err)
			}
			d := devices[0]
			if d.Image != pinned || d.ImageDigest != digest || d.Parameters["board"] != "original" || len(d.Ports) != 3 {
				t.Fatal("device provenance or saved configuration changed")
			}
			data, err := os.ReadFile(filepath.Join(s.Store.Dir(), "devices", d.ID, "files", "persistent"))
			if err != nil || string(data) != "captured device state" {
				t.Fatal("device filesystem was replaced", err)
			}
			reg, err := s.Store.StackRegistration(t.Context(), "cluster")
			if err != nil {
				t.Fatal(err)
			}
			manifest, err := os.ReadFile(reg.Source)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Contains(manifest, []byte(pinned)) || !bytes.Contains(manifest, []byte("original")) || reg.SourceDigest != fmt.Sprintf("sha256:%x", sha256.Sum256(manifest)) {
				t.Fatal("restored manifest did not record pinned replacement")
			}
			after, err := os.ReadFile(filepath.Join(input, "bundle.json"))
			if err != nil || !bytes.Equal(original, after) {
				t.Fatal("input checkpoint was changed", err)
			}
			if _, err := Read(t.Context(), plain); err != nil {
				t.Fatal("original plaintext assets changed", err)
			}
		})
	}
}

func TestRestoreDeviceImageRejectsMismatchBeforeRegistration(t *testing.T) {
	for _, unknown := range []bool{false, true} {
		t.Run(fmt.Sprint(unknown), func(t *testing.T) {
			s, path, descriptor := imageCheckpointFixture(t)
			s.Store = state.MustNew(t.TempDir())
			fixtureBase(t, s.Store)
			library := filepath.Join(t.TempDir(), "new.so")
			if err := os.WriteFile(library, []byte("decoder"), 0600); err != nil {
				t.Fatal(err)
			}
			descriptor.Name = "incompatible"
			called := false
			s.ResolveDeviceImage = func(context.Context, string) (DeviceImageReplacement, error) {
				called = true
				return DeviceImageReplacement{Reference: "localhost/other@sha256:" + strings.Repeat("b", 64), Digest: "sha256:" + strings.Repeat("b", 64), Library: library, Descriptor: descriptor}, nil
			}
			name := "cluster/nic"
			want := "descriptor differs"
			if unknown {
				name = "cluster/missing"
				want = "device was not found"
			}
			err := s.RestoreWithDeviceImages(t.Context(), path, "", map[string]string{name: "localhost/other:fixed"})
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("expected %q, got %v", want, err)
			}
			if unknown && called {
				t.Fatal("resolved package before validating selector")
			}
			machines, err := s.Store.List(t.Context())
			if err != nil || len(machines) != 0 {
				t.Fatal("registered machines after rejected replacement", err)
			}
			devices, err := s.Store.ListDevices(t.Context())
			if err != nil || len(devices) != 0 {
				t.Fatal("registered devices after rejected replacement", err)
			}
		})
	}
}
