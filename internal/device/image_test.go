// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package device

import (
	"io"
	"log"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/NVIDIA/vmctl/internal/clients/deviceregistry"
	"github.com/NVIDIA/vmctl/internal/deviceartifact"
	"github.com/NVIDIA/vmctl/internal/deviceartifact/devicetest"
	"github.com/NVIDIA/vmctl/internal/devicepackage"
	"github.com/NVIDIA/vmctl/internal/domain"
	"github.com/NVIDIA/vmctl/internal/state"
	"github.com/NVIDIA/vmctl/pkg/device"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/registry"
)

func imageService(t *testing.T, filesystem ...bool) (Service, name.Reference, func()) {
	t.Helper()
	server := httptest.NewServer(registry.New(registry.Logger(log.New(io.Discard, "", 0))))
	t.Cleanup(server.Close)
	ref, err := name.NewTag(strings.TrimPrefix(server.URL, "http://")+"/simple:latest", name.Insecure)
	if err != nil {
		t.Fatal(err)
	}
	store := state.MustNew(t.TempDir())
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	b, err := devicetest.Bundle("amd64")
	if err != nil {
		t.Fatal(err)
	}
	if len(filesystem) != 0 {
		b.Metadata.Device.Filesystem = filesystem[0]
		b.Config, err = deviceartifact.Encode(b.Metadata)
		if err != nil {
			t.Fatal(err)
		}
	}
	c := deviceregistry.Client{}
	if _, err := c.Push(t.Context(), ref, []deviceartifact.Bundle{b}, false); err != nil {
		t.Fatal(err)
	}
	return Service{Store: store, Packages: &devicepackage.Service{Store: store, Registry: c, Platform: b.Metadata.Platform, Compiler: devicetest.Sources{}}}, ref, server.Close
}

func TestEnsureImagePullsAndReusesOfflineWithoutToolchain(t *testing.T) {
	s, ref, stop := imageService(t)
	t.Setenv("PATH", t.TempDir())
	d, err := s.EnsureImage(t.Context(), "lab", "simple0", ref.Name())
	if err != nil {
		t.Fatal(err)
	}
	if d.Image != ref.Name() || !deviceartifact.ValidDigest(d.ImageDigest) || d.Build != "" || len(d.Ports) != 2 || d.Ports[0].PeerID != d.Ports[1].BindingID {
		t.Fatal("image identity, digest, or bindings were not persisted")
	}
	stop()
	s.Packages.Registry = nil
	again, err := s.EnsureImage(t.Context(), "lab", "simple0", ref.Name())
	if err != nil || !reflect.DeepEqual(d, again) {
		t.Fatalf("offline identity changed: %v", err)
	}
	// A different stack can consume the saved reference offline as well.
	other, err := s.EnsureImage(t.Context(), "other", "simple0", ref.Name())
	if err != nil || other.ID == d.ID || other.Library != d.Library {
		t.Fatalf("shared package: %v", err)
	}
	if err := s.Remove(t.Context(), d.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(other.Library); err != nil {
		t.Fatal("teardown removed the shared library:", err)
	}
	if _, err := s.EnsureImage(t.Context(), "other", "simple0", ref.Name()); err != nil {
		t.Fatal(err)
	}
}

func TestEnsureImagePinsTagAcrossRefreshAndCacheLoss(t *testing.T) {
	s, ref, _ := imageService(t)
	original, err := s.EnsureImage(t.Context(), "lab", "simple0", ref.Name())
	if err != nil {
		t.Fatal(err)
	}
	b, err := devicetest.Bundle("amd64")
	if err != nil {
		t.Fatal(err)
	}
	b.Metadata.Version = "2.0.0"
	b.Config, err = deviceartifact.Encode(b.Metadata)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Packages.Registry.Push(t.Context(), ref, []deviceartifact.Bundle{b}, true); err != nil {
		t.Fatal(err)
	}
	updated, err := s.Packages.Pull(t.Context(), ref)
	if err != nil || updated.Digest == original.ImageDigest {
		t.Fatalf("refresh did not change tag: %v", err)
	}
	// Reopening state proves the pin is durable rather than in-memory state.
	store := state.MustNew(s.Store.Dir())
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	s.Store, s.Packages.Store = store, store
	again, err := s.EnsureImage(t.Context(), "lab", "simple0", ref.Name())
	if err != nil || !reflect.DeepEqual(again, original) {
		t.Fatalf("tag refresh changed existing identity: %v", err)
	}
	if err := os.RemoveAll(filepath.Dir(original.Library)); err != nil {
		t.Fatal(err)
	}
	again, err = s.EnsureImage(t.Context(), "lab", "simple0", ref.Name())
	if err != nil || !reflect.DeepEqual(again, original) {
		t.Fatalf("cache recovery did not pull pinned digest: %v", err)
	}
	if err := s.Remove(t.Context(), original.ID); err != nil {
		t.Fatal(err)
	}
	replacement, err := s.EnsureImage(t.Context(), "lab", "simple0", ref.Name())
	if err != nil || replacement.ID == original.ID || replacement.ImageDigest != updated.Digest {
		t.Fatalf("recreated device did not use refreshed tag: %v", err)
	}
}

func TestEnsureImageRejectsDeclarationChangesAndCorruption(t *testing.T) {
	s, ref, _ := imageService(t)
	d, err := s.EnsureImage(t.Context(), "lab", "simple0", ref.Name())
	if err != nil {
		t.Fatal(err)
	}
	want := "device declaration changed\n  hint: run 'vm stack down' before rebuilding the device"
	if _, err := s.EnsureImage(t.Context(), "lab", "simple0", ref.Context().Tag("different").Name()); err == nil || err.Error() != want {
		t.Fatalf("changed reference: %v", err)
	}
	if err := os.WriteFile(d.Library, []byte("corrupt"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.EnsureImage(t.Context(), "lab", "simple0", ref.Name()); err == nil {
		t.Fatal("corrupt package was accepted")
	}
	content, err := os.ReadFile(d.Library)
	if err != nil || string(content) != "corrupt" {
		t.Fatalf("corruption was silently overwritten: %v", err)
	}
}

func TestEnsureImageCannotReplaceBuildDeclaration(t *testing.T) {
	s, d := testService(t)
	_, err := s.EnsureImage(t.Context(), "lab", "simple0", "nvcr.io/acme/simple:1.0.0")
	want := "device declaration changed\n  hint: run 'vm stack down' before rebuilding the device"
	if err == nil || err.Error() != want {
		t.Fatalf("build replaced with image: %v", err)
	}
	again, err := s.Resolve(t.Context(), d.ID)
	if err != nil || !reflect.DeepEqual(again, d) {
		t.Fatalf("build identity changed: %v", err)
	}
}

func TestEnsureImageHonorsTeardownFenceBeforePull(t *testing.T) {
	s, ref, _ := imageService(t)
	if err := s.Store.BeginStackTeardown(t.Context(), domain.StackTeardown{Stack: "lab"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.EnsureImage(t.Context(), "lab", "simple0", ref.Name()); err == nil || !strings.Contains(err.Error(), "stack teardown is in progress") {
		t.Fatalf("teardown fence: %v", err)
	}
	entries, err := s.Packages.List(t.Context())
	if err != nil || len(entries) != 0 {
		t.Fatalf("fenced preparation published a package: %v", err)
	}
	devices, err := s.List(t.Context())
	if err != nil || len(devices) != 0 {
		t.Fatalf("fenced preparation published an identity: %v", err)
	}
}

func TestEnsureImageAcceptsExplicitDigestFromCache(t *testing.T) {
	s, ref, stop := imageService(t)
	entry, err := s.Packages.Pull(t.Context(), ref)
	if err != nil {
		t.Fatal(err)
	}
	digestRef := ref.Context().Digest(entry.Digest)
	stop()
	s.Packages.Registry = nil
	d, err := s.EnsureImage(t.Context(), "lab", "simple0", digestRef.Name())
	if err != nil || d.Image != digestRef.Name() || d.ImageDigest != entry.Digest {
		t.Fatalf("cached explicit digest: %v", err)
	}
}

func TestEnsureImageDiagnostics(t *testing.T) {
	for _, scenario := range []string{"reference", "unavailable", "digest", "identity"} {
		t.Run(scenario, func(t *testing.T) {
			s, ref, _ := imageService(t)
			reference := ref.Name()
			var want string
			switch scenario {
			case "reference":
				reference = "simple:1.0.0"
				want = "device image reference is invalid\n  system error: registry reference must include an explicit registry host"
			case "unavailable":
				s.Packages = nil
				want = "device package management is unavailable"
			case "digest", "identity":
				entry, err := s.Packages.Pull(t.Context(), ref)
				if err != nil {
					t.Fatal(err)
				}
				d := domain.VirtualDevice{ID: "saved", Name: "lab/simple0", Stack: "lab", Image: ref.Name(), ImageDigest: entry.Digest, Library: entry.LibraryPath, Descriptor: entry.Metadata.Device}
				if scenario == "digest" {
					d.ImageDigest = "invalid"
					want = "device image digest is invalid"
				} else {
					d.Descriptor.Name = "changed"
					want = "device image does not match its saved identity"
				}
				if err := s.Store.AddDevice(t.Context(), d); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := s.EnsureImage(t.Context(), "lab", "simple0", reference); err == nil || err.Error() != want {
				t.Fatalf("error=%v; want %s", err, want)
			}
		})
	}
}

func TestPrepareImageStagesTagChangeWithoutChangingIdentity(t *testing.T) {
	s, ref, _ := imageService(t, true)
	original, err := s.EnsureImage(t.Context(), "lab", "simple0", ref.Name())
	if err != nil {
		t.Fatal(err)
	}
	retained := filepath.Join(s.Store.Dir(), "devices", original.ID, "files", "retained")
	if err := os.WriteFile(retained, []byte("device data"), 0600); err != nil {
		t.Fatal(err)
	}
	replacement := ref.Context().Tag("2.0.0")
	b, err := devicetest.Bundle("amd64")
	if err != nil {
		t.Fatal(err)
	}
	b.Metadata.Version = "2.0.0"
	b.Metadata.Device.Filesystem = true
	b.Config, err = deviceartifact.Encode(b.Metadata)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Packages.Registry.Push(t.Context(), replacement, []deviceartifact.Bundle{b}, false); err != nil {
		t.Fatal(err)
	}
	candidate, err := s.PrepareImage(t.Context(), "lab", "simple0", replacement.Name())
	if err != nil {
		t.Fatal(err)
	}
	if candidate.Image != replacement.Name() || candidate.ImageDigest == original.ImageDigest || candidate.Library == original.Library {
		t.Fatal("replacement was not resolved")
	}
	saved, err := s.Resolve(t.Context(), original.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(saved, original) {
		t.Fatal("preparation changed saved identity")
	}
	update := domain.DeviceImageUpdate{Expected: original, Desired: candidate}
	if err := s.Store.UpdateDeviceImages(t.Context(), "lab", []domain.DeviceImageUpdate{update}); err != nil {
		t.Fatal(err)
	}
	s.Packages.Registry = nil
	again, err := s.PrepareImage(t.Context(), "lab", "simple0", replacement.Name())
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(again, candidate) {
		t.Fatal("replacement was not pinned durably")
	}
	data, err := os.ReadFile(retained)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "device data" {
		t.Fatal("update changed persistent device files")
	}
	if !reflect.DeepEqual(original.Ports, again.Ports) {
		t.Fatal("update changed port identities")
	}
}

func TestPrepareImageRejectsIncompatibleDescriptorBeforeMutation(t *testing.T) {
	for _, change := range []string{"ports", "filesystem", "pci"} {
		t.Run(change, func(t *testing.T) {
			s, ref, _ := imageService(t)
			original, err := s.EnsureImage(t.Context(), "lab", "simple0", ref.Name())
			if err != nil {
				t.Fatal(err)
			}
			b, err := devicetest.Bundle("amd64")
			if err != nil {
				t.Fatal(err)
			}
			switch change {
			case "ports":
				b.Metadata.Device.Ports["third"] = b.Metadata.Device.Ports["left"]
			case "filesystem":
				b.Metadata.Device.Filesystem = true
			case "pci":
				p := b.Metadata.Device.Ports["left"]
				p.BARs = []uint64{8192}
				b.Metadata.Device.Ports["left"] = p
			}
			b.Config, err = deviceartifact.Encode(b.Metadata)
			if err != nil {
				t.Fatal(err)
			}
			replacement := ref.Context().Tag("2.0.0")
			if _, err := s.Packages.Registry.Push(t.Context(), replacement, []deviceartifact.Bundle{b}, false); err != nil {
				t.Fatal(err)
			}
			_, err = s.PrepareImage(t.Context(), "lab", "simple0", replacement.Name())
			want := "device image is incompatible with its saved identity\n  device: lab/simple0\n  hint: use an image with the same device descriptor or run 'vm stack down' before recreating the device"
			if err == nil || err.Error() != want {
				t.Fatalf("error=%v; want %s", err, want)
			}
			saved, err := s.Resolve(t.Context(), original.ID)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(saved, original) {
				t.Fatal("incompatible package changed saved identity")
			}
		})
	}
}

func TestPrepareImageRejectsUnsupportedAttachedGuest(t *testing.T) {
	s, ref, _ := imageService(t)
	original, err := s.EnsureImage(t.Context(), "lab", "simple0", ref.Name())
	if err != nil {
		t.Fatal(err)
	}
	machine := domain.Machine{ID: "host", Name: "host", Stack: "lab", Arch: "x86_64", State: domain.MachineStopped,
		Devices: []domain.DeviceAttachment{{Name: "dev", DeviceID: original.ID, Source: original.Name, Port: "left", Library: original.Library, Descriptor: original.Descriptor}}}
	if err := s.Store.Add(t.Context(), machine); err != nil {
		t.Fatal(err)
	}
	b, err := devicetest.Bundle("amd64")
	if err != nil {
		t.Fatal(err)
	}
	b.Metadata.GuestArchitectures = []string{"aarch64"}
	b.Metadata.GuestMachines = []string{"virt"}
	b.Config, err = deviceartifact.Encode(b.Metadata)
	if err != nil {
		t.Fatal(err)
	}
	replacement := ref.Context().Tag("arm-guests")
	if _, err := s.Packages.Registry.Push(t.Context(), replacement, []deviceartifact.Bundle{b}, false); err != nil {
		t.Fatal(err)
	}
	_, err = s.PrepareImage(t.Context(), "lab", "simple0", replacement.Name())
	want := "device package is incompatible with this guest\n  guest architecture: x86_64\n  guest machine: q35\n  supported architectures: aarch64\n  supported machines: virt"
	if err == nil || err.Error() != want {
		t.Fatalf("error=%v want %s", err, want)
	}
	saved, err := s.Resolve(t.Context(), original.ID)
	if err != nil {
		t.Fatal(err)
	}
	if saved.ImageDigest != original.ImageDigest {
		t.Fatal("incompatible guest update changed package")
	}
}

func TestPrepareImageDoesNotCheckGuestArchitectureForChipAttachments(t *testing.T) {
	s, ref, _ := imageService(t)
	bundle, err := devicetest.Bundle("amd64")
	if err != nil {
		t.Fatal(err)
	}
	bundle.Metadata.Device.Ports["right"] = device.PCIInterface{Chip: true}
	bundle.Config, err = deviceartifact.Encode(bundle.Metadata)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Packages.Registry.Push(t.Context(), ref, []deviceartifact.Bundle{bundle}, true); err != nil {
		t.Fatal(err)
	}
	original, err := s.EnsureImage(t.Context(), "lab", "simple0", ref.Name())
	if err != nil {
		t.Fatal(err)
	}
	machine := domain.Machine{ID: "chip-host", Name: "chip-host", Stack: "lab", Arch: "aarch64", MachineType: "virt", State: domain.MachineStopped,
		Devices: []domain.DeviceAttachment{{Name: "chip", DeviceID: original.ID, Source: original.Name, Port: "right", Library: original.Library, Descriptor: original.Descriptor, Lifecycle: []string{"ensure_on"}}}}
	if err := s.Store.Add(t.Context(), machine); err != nil {
		t.Fatal(err)
	}
	bundle.Metadata.Version = "2.0.0"
	bundle.Config, err = deviceartifact.Encode(bundle.Metadata)
	if err != nil {
		t.Fatal(err)
	}
	replacement := ref.Context().Tag("2.0.0")
	if _, err := s.Packages.Registry.Push(t.Context(), replacement, []deviceartifact.Bundle{bundle}, false); err != nil {
		t.Fatal(err)
	}
	candidate, err := s.PrepareImage(t.Context(), "lab", "simple0", replacement.Name())
	if err != nil {
		t.Fatal(err)
	}
	if candidate.ID != original.ID || candidate.ImageDigest == original.ImageDigest {
		t.Fatal("chip attachment prevented image update")
	}
}

func TestPrepareImageUpdatesCheckpointCapabilityWithoutReplacingIdentity(t *testing.T) {
	s, ref, _ := imageService(t, true)
	original, err := s.EnsureImage(t.Context(), "lab", "simple0", ref.Name())
	if err != nil {
		t.Fatal(err)
	}
	retained := filepath.Join(s.Store.Dir(), "devices", original.ID, "files", "retained")
	if err = os.WriteFile(retained, []byte("firmware"), 0600); err != nil {
		t.Fatal(err)
	}
	b, err := devicetest.Bundle("amd64")
	if err != nil {
		t.Fatal(err)
	}
	b.Metadata.Device.Filesystem = true
	for name, p := range b.Metadata.Device.Ports {
		p.Checkpoint = true
		b.Metadata.Device.Ports[name] = p
	}
	b.Config, err = deviceartifact.Encode(b.Metadata)
	if err != nil {
		t.Fatal(err)
	}
	replacement := ref.Context().Tag("checkpoint")
	if _, err = s.Packages.Registry.Push(t.Context(), replacement, []deviceartifact.Bundle{b}, false); err != nil {
		t.Fatal(err)
	}
	candidate, err := s.PrepareImage(t.Context(), "lab", "simple0", replacement.Name())
	if err != nil {
		t.Fatal(err)
	}
	if candidate.ID != original.ID || !reflect.DeepEqual(candidate.Ports, original.Ports) || !candidate.Descriptor.Ports["left"].Checkpoint {
		t.Fatal("checkpoint update changed identity or lost capability")
	}
	if err = s.Store.UpdateDeviceImages(t.Context(), "lab", []domain.DeviceImageUpdate{{Expected: original, Desired: candidate}}); err != nil {
		t.Fatal(err)
	}
	saved, err := s.Resolve(t.Context(), original.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !saved.Descriptor.Ports["left"].Checkpoint || !reflect.DeepEqual(saved.Ports, original.Ports) {
		t.Fatal("descriptor update was not persisted")
	}
	data, err := os.ReadFile(retained)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "firmware" {
		t.Fatal("persistent device state changed")
	}
	// A normal package rollback may remove checkpoint hooks without changing PCI hardware.
	rollback, err := s.PrepareImage(t.Context(), "lab", "simple0", ref.Name())
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Store.UpdateDeviceImages(t.Context(), "lab", []domain.DeviceImageUpdate{{Expected: saved, Desired: rollback}}); err != nil {
		t.Fatal(err)
	}
}

func TestPrepareImageRetainsRestoredLibraryAndRejectsCorruption(t *testing.T) {
	s, ref, _ := imageService(t)
	original, err := s.EnsureImage(t.Context(), "lab", "simple0", ref.Name())
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(original.Library)
	if err != nil {
		t.Fatal(err)
	}
	restored := original
	restored.Library = filepath.Join(t.TempDir(), "restored.so")
	if err := os.WriteFile(restored.Library, data, 0600); err != nil {
		t.Fatal(err)
	}
	entry, err := s.Packages.Resolve(t.Context(), original.ImageDigest)
	if err != nil {
		t.Fatal(err)
	}
	declared := origin{image: original.Image}
	again, err := s.adopt(t.Context(), restored, declared, entry)
	if err != nil || !reflect.DeepEqual(restored, again) {
		t.Fatalf("relocated verified library changed identity: %v", err)
	}
	if err := os.WriteFile(restored.Library, []byte("modified"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.adopt(t.Context(), restored, declared, entry); err == nil {
		t.Fatal("modified restored library accepted")
	}
}
